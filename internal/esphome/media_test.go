package esphome

import (
	"encoding/hex"
	"testing"
)

// The wanted bytes are SerializeToString of the same messages built with
// aioesphomeapi 46.30.0's api_pb2, and of the commands its client's
// media_player_command builds.
func TestMediaPlayerMatchesAioesphomeapi(t *testing.T) {
	var got []MediaCommand
	flac := MediaFormat{Format: "flac", SampleRate: 48000, Channels: 2, SampleBytes: 2}
	announce := flac
	announce.Announcement = true
	m := &MediaPlayer{ID: "media_player", Name: "Media player", Formats: []MediaFormat{flac, announce}, Set: func(c MediaCommand) { got = append(got, c) }}
	_, list := m.listEntities(key(m))
	for _, c := range []struct {
		name string
		got  []byte
		want string
	}{
		{"ListEntitiesMediaPlayerResponse", list, "0a0c6d656469615f706c6179657215c1100f851a0c4d6564696120706c6179657240014a0e0a04666c61631080f702180228024a100a04666c61631080f702180220012802"},
		{"MediaPlayerStateResponse playing, muted", mediaPlayerState(key(m), MediaPlaying, 0.5, true), "0dc1100f8510021d0000003f2001"},
		{"MediaPlayerStateResponse idle", mediaPlayerState(key(m), MediaIdle, 0.3, false), "0dc1100f8510011d9a99993e"},
	} {
		if got := hex.EncodeToString(c.got); got != c.want {
			t.Errorf("%s:\n%s\nwant %s", c.name, got, c.want)
		}
	}
	for _, c := range []struct {
		name string
		hex  string
		want MediaCommand
	}{
		{"play a URL", "0dc1100f8530013a30687474703a2f2f68613a383132332f6170692f657370686f6d652f66666d7065675f70726f78792f782f792e666c6163",
			MediaCommand{URL: "http://ha:8123/api/esphome/ffmpeg_proxy/x/y.flac"}},
		{"announce", "0dc1100f8530013a10687474703a2f2f68612f612e666c616340014801", MediaCommand{URL: "http://ha/a.flac", Announcement: true}},
		{"enqueue", "0dc1100f851001180830013a10687474703a2f2f68612f622e666c61634001", MediaCommand{HasCommand: true, Command: 8, URL: "http://ha/b.flac"}},
		{"play", "0dc1100f851001", MediaCommand{HasCommand: true, Command: MediaPlay}},
		{"pause", "0dc1100f8510011801", MediaCommand{HasCommand: true, Command: MediaPause}},
		{"stop", "0dc1100f8510011802", MediaCommand{HasCommand: true, Command: MediaStop}},
		{"mute", "0dc1100f8510011803", MediaCommand{HasCommand: true, Command: MediaMute}},
		{"volume 0.3", "0dc1100f8520012d9a99993e", MediaCommand{HasVolume: true, Volume: 0.3}},
		{"volume 0", "0dc1100f852001", MediaCommand{HasVolume: true}},
		{"volume up", "0dc1100f8510011806", MediaCommand{HasCommand: true, Command: MediaVolumeUp}},
	} {
		got = nil
		b, _ := hex.DecodeString(c.hex)
		fields, err := decode(b)
		if err != nil {
			t.Fatal(c.name, err)
		}
		f := fieldMap(fields)
		if uint32(f[1].value) != key(m) || f[1].wire != wireFixed32 {
			t.Errorf("%s: key %08x", c.name, f[1].value)
		}
		m.command(f)
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
