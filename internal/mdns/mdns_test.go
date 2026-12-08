package mdns

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

var testZone = zone{
	host: "luna",
	addr: netip.MustParseAddr("192.0.2.7"),
	services: []Service{
		{Type: "_http._tcp", Port: 80},
		{Type: "_esphomelib._tcp", Port: 6053, Text: []string{"mac=0123456789ab", "api_encryption_supported=Noise_NNpsk0_25519_ChaChaPoly_SHA256"}},
	},
}

func query(t *testing.T, id uint16, questions ...dnsmessage.Question) []byte {
	t.Helper()
	m := dnsmessage.Message{Header: dnsmessage.Header{ID: id}, Questions: questions}
	packed, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return packed
}

func question(name string, kind dnsmessage.Type) dnsmessage.Question {
	return dnsmessage.Question{Name: dnsmessage.MustNewName(name), Type: kind, Class: dnsmessage.ClassINET}
}

func describe(resources []dnsmessage.Resource) []string {
	var lines []string
	for _, r := range resources {
		flush := ""
		if r.Header.Class&topBit != 0 {
			flush = " flush"
		}
		var body string
		switch b := r.Body.(type) {
		case *dnsmessage.AResource:
			body = "A " + netip.AddrFrom4(b.A).String()
		case *dnsmessage.PTRResource:
			body = "PTR " + b.PTR.String()
		case *dnsmessage.SRVResource:
			body = fmt.Sprintf("SRV %d %s", b.Port, b.Target)
		case *dnsmessage.TXTResource:
			body = "TXT " + strings.Join(b.TXT, "|")
		case *dnsmessage.UnknownResource:
			body = fmt.Sprintf("type %d % x", b.Type, b.Data)
		}
		lines = append(lines, fmt.Sprintf("%s %d%s %s", r.Header.Name, r.Header.TTL, flush, body))
	}
	return lines
}

func unpack(t *testing.T, packed []byte) dnsmessage.Message {
	t.Helper()
	var m dnsmessage.Message
	if err := m.Unpack(packed); err != nil {
		t.Fatal(err)
	}
	return m
}

const (
	hostA    = "luna.local. 120 flush A 192.0.2.7"
	httpPTR  = "_http._tcp.local. 4500 PTR luna._http._tcp.local."
	httpSRV  = "luna._http._tcp.local. 120 flush SRV 80 luna.local."
	httpTXT  = "luna._http._tcp.local. 4500 flush TXT "
	espPTR   = "_esphomelib._tcp.local. 4500 PTR luna._esphomelib._tcp.local."
	espSRV   = "luna._esphomelib._tcp.local. 120 flush SRV 6053 luna.local."
	espTXT   = "luna._esphomelib._tcp.local. 4500 flush TXT mac=0123456789ab|api_encryption_supported=Noise_NNpsk0_25519_ChaChaPoly_SHA256"
	listHTTP = "_services._dns-sd._udp.local. 4500 PTR _http._tcp.local."
	listESP  = "_services._dns-sd._udp.local. 4500 PTR _esphomelib._tcp.local."
	hostNSEC = "luna.local. 120 flush type 47 04 6c 75 6e 61 05 6c 6f 63 61 6c 00 00 01 40"
)

func TestReply(t *testing.T) {
	unicast := question("luna.local.", dnsmessage.TypeA)
	unicast.Class |= topBit
	chaos := question("luna.local.", dnsmessage.TypeA)
	chaos.Class = dnsmessage.ClassCHAOS
	for _, c := range []struct {
		name                string
		questions           []dnsmessage.Question
		answers, additional []string
	}{
		{"host address", []dnsmessage.Question{question("luna.local.", dnsmessage.TypeA)}, []string{hostA}, nil},
		{"mixed case", []dnsmessage.Question{question("LuNa.LOCAL.", dnsmessage.TypeA)}, []string{hostA}, nil},
		{"unicast-response bit", []dnsmessage.Question{unicast}, []string{hostA}, nil},
		{"any type for the host", []dnsmessage.Question{question("luna.local.", dnsmessage.TypeALL)}, []string{hostA}, nil},
		{"no IPv6 address", []dnsmessage.Question{question("luna.local.", dnsmessage.TypeAAAA)}, []string{hostNSEC}, nil},
		{"both address types", []dnsmessage.Question{question("luna.local.", dnsmessage.TypeA), question("luna.local.", dnsmessage.TypeAAAA)}, []string{hostA, hostNSEC}, nil},
		{"browse", []dnsmessage.Question{question("_http._tcp.local.", dnsmessage.TypePTR)}, []string{httpPTR}, []string{hostA, httpSRV, httpTXT}},
		{"browse the other service", []dnsmessage.Question{question("_esphomelib._tcp.local.", dnsmessage.TypePTR)}, []string{espPTR}, []string{hostA, espSRV, espTXT}},
		{"service", []dnsmessage.Question{question("luna._http._tcp.local.", dnsmessage.TypeSRV)}, []string{httpSRV}, []string{hostA}},
		{"text", []dnsmessage.Question{question("luna._http._tcp.local.", dnsmessage.TypeTXT)}, []string{httpTXT}, nil},
		{"service and text", []dnsmessage.Question{question("luna._esphomelib._tcp.local.", dnsmessage.TypeALL)}, []string{espSRV, espTXT}, []string{hostA}},
		{"service types", []dnsmessage.Question{question("_services._dns-sd._udp.local.", dnsmessage.TypePTR)}, []string{listHTTP, listESP}, nil},
		{"the same question twice", []dnsmessage.Question{question("luna.local.", dnsmessage.TypeA), question("luna.local.", dnsmessage.TypeA)}, []string{hostA}, nil},
		{"another host", []dnsmessage.Question{question("sol.local.", dnsmessage.TypeA)}, nil, nil},
		{"another service", []dnsmessage.Question{question("_ipp._tcp.local.", dnsmessage.TypePTR)}, nil, nil},
		{"another instance", []dnsmessage.Question{question("sol._http._tcp.local.", dnsmessage.TypeSRV)}, nil, nil},
		{"wrong type for a service name", []dnsmessage.Question{question("_http._tcp.local.", dnsmessage.TypeA)}, nil, nil},
		{"wrong class", []dnsmessage.Question{chaos}, nil, nil},
		{"no question", nil, nil, nil},
	} {
		packed := testZone.reply(query(t, 7, c.questions...), false)
		if c.answers == nil {
			if packed != nil {
				t.Errorf("%s: answered %v", c.name, describe(unpack(t, packed).Answers))
			}
			continue
		}
		if packed == nil {
			t.Errorf("%s: no answer", c.name)
			continue
		}
		m := unpack(t, packed)
		if !m.Response || !m.Authoritative || m.ID != 0 || len(m.Questions) != 0 {
			t.Errorf("%s: header %+v with %d questions", c.name, m.Header, len(m.Questions))
		}
		if got := describe(m.Answers); !slices.Equal(got, c.answers) {
			t.Errorf("%s: answers\n%s\nwant\n%s", c.name, strings.Join(got, "\n"), strings.Join(c.answers, "\n"))
		}
		if got := describe(m.Additionals); !slices.Equal(got, c.additional) {
			t.Errorf("%s: additionals\n%s\nwant\n%s", c.name, strings.Join(got, "\n"), strings.Join(c.additional, "\n"))
		}
	}
}

func TestLegacyReply(t *testing.T) {
	q := question("_http._tcp.local.", dnsmessage.TypePTR)
	m := unpack(t, testZone.reply(query(t, 4242, q), true))
	if !m.Response || !m.Authoritative || m.ID != 4242 || len(m.Questions) != 1 || m.Questions[0] != q {
		t.Errorf("header %+v, questions %v", m.Header, m.Questions)
	}
	if got, want := describe(m.Answers), []string{"_http._tcp.local. 10 PTR luna._http._tcp.local."}; !slices.Equal(got, want) {
		t.Errorf("answers %v", got)
	}
	want := []string{"luna.local. 10 A 192.0.2.7", "luna._http._tcp.local. 10 SRV 80 luna.local.", "luna._http._tcp.local. 10 TXT "}
	if got := describe(m.Additionals); !slices.Equal(got, want) {
		t.Errorf("additionals %v", got)
	}
}

func TestReplyIgnores(t *testing.T) {
	response := dnsmessage.Message{Header: dnsmessage.Header{Response: true}, Questions: []dnsmessage.Question{question("luna.local.", dnsmessage.TypeA)}}
	packed, _ := response.Pack()
	update := dnsmessage.Message{Header: dnsmessage.Header{OpCode: 5}, Questions: []dnsmessage.Question{question("luna.local.", dnsmessage.TypeA)}}
	updatePacked, _ := update.Pack()
	failed := dnsmessage.Message{Header: dnsmessage.Header{RCode: dnsmessage.RCodeNameError}, Questions: []dnsmessage.Question{question("luna.local.", dnsmessage.TypeA)}}
	failedPacked, _ := failed.Pack()
	whole := query(t, 1, question("luna.local.", dnsmessage.TypeA))
	for name, packet := range map[string][]byte{"a response": packed, "another opcode": updatePacked, "a response code": failedPacked, "nothing": nil, "garbage": []byte("not DNS at all"), "a cut-off query": whole[:len(whole)-3]} {
		if reply := testZone.reply(packet, false); reply != nil {
			t.Errorf("%s was answered", name)
		}
	}
	if reply := (zone{host: "luna"}).reply(whole, false); reply != nil {
		t.Error("a query was answered without an address")
	}
}

func TestAnnouncementAndGoodbye(t *testing.T) {
	web := zone{host: "luna", addr: testZone.addr, services: testZone.services[:1]}
	m := unpack(t, announcement(web.records()))
	if !m.Response || !m.Authoritative || m.ID != 0 || len(m.Questions) != 0 {
		t.Errorf("header %+v", m.Header)
	}
	if got, want := describe(m.Answers), []string{hostA, listHTTP, httpPTR, httpSRV, httpTXT}; !slices.Equal(got, want) {
		t.Errorf("announcement\n%s", strings.Join(got, "\n"))
	}

	if gone := withdrawn(web.records(), web.records()); len(gone) != 0 {
		t.Errorf("nothing changed, %d records withdrawn", len(gone))
	}
	m = unpack(t, goodbye(withdrawn(testZone.records(), web.records())))
	want := []string{
		"_services._dns-sd._udp.local. 0 PTR _esphomelib._tcp.local.",
		"_esphomelib._tcp.local. 0 PTR luna._esphomelib._tcp.local.",
		"luna._esphomelib._tcp.local. 0 flush SRV 6053 luna.local.",
		"luna._esphomelib._tcp.local. 0 flush TXT mac=0123456789ab|api_encryption_supported=Noise_NNpsk0_25519_ChaChaPoly_SHA256",
	}
	if got := describe(m.Answers); !slices.Equal(got, want) {
		t.Errorf("goodbye for a removed service\n%s", strings.Join(got, "\n"))
	}

	renamed := zone{host: "sol", addr: web.addr, services: web.services}
	m = unpack(t, goodbye(withdrawn(web.records(), renamed.records())))
	want = []string{
		"luna.local. 0 flush A 192.0.2.7",
		"_http._tcp.local. 0 PTR luna._http._tcp.local.",
		"luna._http._tcp.local. 0 flush SRV 80 luna.local.",
		"luna._http._tcp.local. 0 flush TXT ",
	}
	if got := describe(m.Answers); !slices.Equal(got, want) {
		t.Errorf("goodbye for a renamed host\n%s", strings.Join(got, "\n"))
	}

	text := zone{host: "luna", addr: web.addr, services: []Service{{Type: "_http._tcp", Port: 80, Text: []string{"path=/"}}}}
	m = unpack(t, goodbye(withdrawn(web.records(), text.records())))
	if got := describe(m.Answers); !slices.Equal(got, []string{"luna._http._tcp.local. 0 flush TXT "}) {
		t.Errorf("goodbye for a changed text\n%s", strings.Join(got, "\n"))
	}
}
