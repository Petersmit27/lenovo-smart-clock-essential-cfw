// Package mdns answers multicast DNS queries for the clock's host name and
// services, and announces them.
package mdns

import (
	"net/netip"
	"reflect"
	"slices"
	"strings"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	hostTTL   = 120
	otherTTL  = 4500
	legacyTTL = 10
	// The top bit of the class: cache flush in a record, and a request for
	// a unicast response in a question.
	topBit = 1 << 15

	typeNSEC    dnsmessage.Type = 47
	serviceList                 = "_services._dns-sd._udp.local."
)

// Service is one DNS-SD service on the clock. Type is like "_http._tcp",
// Text holds "key=value" strings.
type Service struct {
	Type string
	Port uint16
	Text []string
}

type zone struct {
	host     string
	addr     netip.Addr
	services []Service
}

type record struct {
	dnsmessage.Resource
	kind dnsmessage.Type
	// unique records get the cache-flush bit; PTR records are shared.
	unique bool
	// service is the index of the record's service, -1 without one.
	service int
}

func (z zone) records() []record {
	host := dnsmessage.MustNewName(z.host + ".local.")
	header := func(name dnsmessage.Name, ttl uint32) dnsmessage.ResourceHeader {
		return dnsmessage.ResourceHeader{Name: name, Class: dnsmessage.ClassINET, TTL: ttl}
	}
	records := []record{{dnsmessage.Resource{Header: header(host, hostTTL), Body: &dnsmessage.AResource{A: z.addr.As4()}}, dnsmessage.TypeA, true, -1}}
	for i, s := range z.services {
		kind := dnsmessage.MustNewName(s.Type + ".local.")
		instance := dnsmessage.MustNewName(z.host + "." + s.Type + ".local.")
		text := s.Text
		if len(text) == 0 {
			text = []string{""}
		}
		records = append(records,
			record{dnsmessage.Resource{Header: header(dnsmessage.MustNewName(serviceList), otherTTL), Body: &dnsmessage.PTRResource{PTR: kind}}, dnsmessage.TypePTR, false, -1},
			record{dnsmessage.Resource{Header: header(kind, otherTTL), Body: &dnsmessage.PTRResource{PTR: instance}}, dnsmessage.TypePTR, false, i},
			record{dnsmessage.Resource{Header: header(instance, hostTTL), Body: &dnsmessage.SRVResource{Port: s.Port, Target: host}}, dnsmessage.TypeSRV, true, i},
			record{dnsmessage.Resource{Header: header(instance, otherTTL), Body: &dnsmessage.TXTResource{TXT: text}}, dnsmessage.TypeTXT, true, i})
	}
	return records
}

// onlyA is the NSEC record that says the host name has an A record and
// nothing else, so that a resolver asking for AAAA does not wait for one.
func (z zone) onlyA() record {
	var data []byte
	for label := range strings.SplitSeq(z.host+".local", ".") {
		data = append(append(data, byte(len(label))), label...)
	}
	data = append(data, 0, 0, 1, 0x40)
	return record{dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName(z.host + ".local."), Class: dnsmessage.ClassINET, TTL: hostTTL},
		Body:   &dnsmessage.UnknownResource{Type: typeNSEC, Data: data},
	}, typeNSEC, true, -1}
}

// answer gives the records that answer the questions, and the ones the
// client would ask for next: SRV, TXT and A with a service's PTR, A with
// an SRV.
func (z zone) answer(questions []dnsmessage.Question) (answers, additionals []record) {
	all := z.records()
	picked := make([]bool, len(all))
	nsec := false
	for _, q := range questions {
		if class := q.Class &^ topBit; class != dnsmessage.ClassINET && class != dnsmessage.ClassANY {
			continue
		}
		for i, r := range all {
			if !picked[i] && strings.EqualFold(r.Header.Name.String(), q.Name.String()) && (q.Type == r.kind || q.Type == dnsmessage.TypeALL) {
				picked[i] = true
				answers = append(answers, r)
			}
		}
		if !nsec && q.Type != dnsmessage.TypeA && q.Type != dnsmessage.TypeALL && strings.EqualFold(z.host+".local.", q.Name.String()) {
			nsec = true
			answers = append(answers, z.onlyA())
		}
	}
	for i, r := range all {
		if !picked[i] && slices.ContainsFunc(answers, func(a record) bool {
			switch {
			case a.kind == dnsmessage.TypePTR && a.service >= 0:
				return r.service == a.service || r.kind == dnsmessage.TypeA
			case a.kind == dnsmessage.TypeSRV:
				return r.kind == dnsmessage.TypeA
			}
			return false
		}) {
			additionals = append(additionals, r)
		}
	}
	return answers, additionals
}

// reply builds the response to a query, or nil when it asks for nothing
// the zone has. A legacy query came from a port other than 5353: its
// response goes back to the sender alone, with the question, the query's
// ID, short TTLs and no cache-flush bit.
func (z zone) reply(query []byte, legacy bool) []byte {
	var p dnsmessage.Parser
	h, err := p.Start(query)
	if err != nil || !z.addr.IsValid() || h.Response || h.OpCode != 0 || h.RCode != 0 {
		return nil
	}
	questions, err := p.AllQuestions()
	if err != nil {
		return nil
	}
	answers, additionals := z.answer(questions)
	if len(answers) == 0 {
		return nil
	}
	if !legacy {
		return message(0, nil, answers, additionals, false)
	}
	return message(h.ID, questions, answers, additionals, true)
}

func message(id uint16, questions []dnsmessage.Question, answers, additionals []record, legacy bool) []byte {
	m := dnsmessage.Message{Header: dnsmessage.Header{ID: id, Response: true, Authoritative: true}, Questions: questions}
	for _, section := range []struct {
		records []record
		out     *[]dnsmessage.Resource
	}{{answers, &m.Answers}, {additionals, &m.Additionals}} {
		for _, r := range section.records {
			res := r.Resource
			if legacy {
				res.Header.TTL = min(res.Header.TTL, legacyTTL)
			} else if r.unique {
				res.Header.Class |= topBit
			}
			*section.out = append(*section.out, res)
		}
	}
	packed, err := m.Pack()
	if err != nil {
		return nil
	}
	return packed
}

// announcement is the unsolicited response with all records.
func announcement(records []record) []byte {
	return message(0, nil, records, nil, false)
}

// goodbye tells the network to forget the records: the same response with
// every TTL at 0.
func goodbye(records []record) []byte {
	gone := slices.Clone(records)
	for i := range gone {
		gone[i].Header.TTL = 0
	}
	return announcement(gone)
}

// withdrawn gives the records of old that are not in current.
func withdrawn(old, current []record) []record {
	return slices.DeleteFunc(slices.Clone(old), func(r record) bool {
		return slices.ContainsFunc(current, func(c record) bool { return reflect.DeepEqual(r, c) })
	})
}
