package esphome

const (
	typeListEntitiesMediaPlayer = 63
	typeMediaPlayerState        = 64
	typeMediaPlayerCommand      = 65
)

// MediaState is a media player's state. Home Assistant has no state for an
// announcement, so it is reported as playing.
type MediaState int

const (
	MediaIdle    MediaState = 1
	MediaPlaying MediaState = 2
	MediaPaused  MediaState = 3
)

// The commands of MediaCommand.
const (
	MediaPlay       = 0
	MediaPause      = 1
	MediaStop       = 2
	MediaMute       = 3
	MediaUnmute     = 4
	MediaToggle     = 5
	MediaVolumeUp   = 6
	MediaVolumeDown = 7
)

// MediaFormat is an audio format the player takes. Home Assistant converts
// media to the first format for its purpose.
type MediaFormat struct {
	Format       string
	SampleRate   uint32
	Channels     uint32
	SampleBytes  uint32
	Announcement bool
}

// MediaCommand is what Home Assistant asks of the player: a command, a
// volume from 0 to 1, a URL to play, or several of them.
type MediaCommand struct {
	HasCommand   bool
	Command      int
	HasVolume    bool
	Volume       float32
	URL          string
	Announcement bool
}

// MediaPlayer plays URLs that Home Assistant sends. Below API 1.11 Home
// Assistant gives it play media, browse, stop, volume, mute and announce,
// and pause and play because it supports pause.
type MediaPlayer struct {
	ID      string
	Name    string
	Formats []MediaFormat
	Set     func(MediaCommand)
}

func (m *MediaPlayer) ObjectID() string { return m.ID }

func (m *MediaPlayer) listEntities(key uint32) (uint16, []byte) {
	var e encoder
	e.string(1, m.ID)
	e.fixed32(2, key)
	e.string(3, m.Name)
	e.bool(8, true)
	for _, f := range m.Formats {
		var sub encoder
		sub.string(1, f.Format)
		sub.uint(2, uint64(f.SampleRate))
		sub.uint(3, uint64(f.Channels))
		sub.bool(4, f.Announcement)
		sub.uint(5, uint64(f.SampleBytes))
		e.string(9, string(sub))
	}
	return typeListEntitiesMediaPlayer, e
}

func (m *MediaPlayer) commandType() uint16 { return typeMediaPlayerCommand }

func (m *MediaPlayer) command(f map[int]field) {
	c := MediaCommand{HasCommand: f[2].value != 0, Command: int(f[3].value), HasVolume: f[4].value != 0, Volume: float32Field(f[5])}
	if f[6].value != 0 {
		c.URL = string(f[7].bytes)
	}
	c.Announcement = f[8].value != 0 && f[9].value != 0
	m.Set(c)
}

func mediaPlayerState(key uint32, state MediaState, volume float32, muted bool) []byte {
	var e encoder
	e.fixed32(1, key)
	e.uint(2, uint64(state))
	e.float(3, volume)
	e.bool(4, muted)
	return e
}

func (s *Server) SetMediaPlayer(e *MediaPlayer, state MediaState, volume float32, muted bool) {
	k := key(e)
	s.setState(k, typeMediaPlayerState, mediaPlayerState(k, state, volume, muted))
}
