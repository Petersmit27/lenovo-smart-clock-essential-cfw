package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/settings"
)

var (
	wakeHelperPath = "/data/cfw/bin/wakeword"
	wakeModelsDir  = "/data/cfw/bin/wakeword-models"
	wakeBackoffMax = 5 * time.Minute
)

const (
	wakeAudioBuffer = 16
	// echoGuard is how long after the speaker has stopped a wake word is
	// still taken as its echo.
	echoGuard = time.Second
)

// voicePECutoffs are the probability cutoffs for each sensitivity that the
// Home Assistant Voice PE firmware uses for the models the clock ships,
// okay_nabu 20241226.3 and hey_jarvis v2; the first is the manifest's.
var voicePECutoffs = map[string][]float64{"okay_nabu": {0.85, 0.69, 0.56}, "hey_jarvis": {0.97, 0.92, 0.83}}

// cutoff is the model's cutoff for the sensitivity. A model the Voice PE
// does not ship goes down from its manifest's cutoff by hey_jarvis's steps.
func cutoff(m wakeModel, sensitivity string) float64 {
	i := max(slices.Index(settings.Sensitivities, sensitivity), 0)
	if c, ok := voicePECutoffs[m.ID]; ok && c[0] == m.Cutoff {
		return c[i]
	}
	jarvis := voicePECutoffs["hey_jarvis"]
	return max(m.Cutoff-jarvis[0]+jarvis[i], 0.01)
}

// wakeModel is a microWakeWord model with the values of its manifest.
type wakeModel struct {
	ID        string
	Phrase    string
	Languages []string
	Path      string
	Cutoff    float64
	Window    int
	Arena     int
	Step      int
}

type wakeManifest struct {
	Type      string   `json:"type"`
	WakeWord  string   `json:"wake_word"`
	Model     string   `json:"model"`
	Languages []string `json:"trained_languages"`
	Version   int      `json:"version"`
	Micro     struct {
		Cutoff float64 `json:"probability_cutoff"`
		Window int     `json:"sliding_window_size"`
		Arena  int     `json:"tensor_arena_size"`
		Step   int     `json:"feature_step_size"`
	} `json:"micro"`
}

// loadWakeModels reads the version 2 manifests in dir; the id of a model is
// its manifest's file name without .json.
func loadWakeModels(dir string) ([]wakeModel, error) {
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	var models []wakeModel
	var problems []string
	for _, p := range paths {
		m, err := loadWakeModel(p)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", filepath.Base(p), err))
			continue
		}
		models = append(models, m)
	}
	if problems != nil {
		return models, errors.New(strings.Join(problems, "; "))
	}
	return models, nil
}

func loadWakeModel(path string) (wakeModel, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return wakeModel{}, err
	}
	var m wakeManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return wakeModel{}, err
	}
	mm := m.Micro
	if m.Type != "micro" || m.Version != 2 || m.WakeWord == "" || m.Model == "" || strings.Contains(m.Model, "/") ||
		mm.Cutoff <= 0 || mm.Cutoff > 1 || mm.Window < 1 || mm.Window > 1000 || mm.Arena < 1 || mm.Arena > 4<<20 || mm.Step < 1 {
		return wakeModel{}, errors.New("not a version 2 microWakeWord manifest")
	}
	model := filepath.Join(filepath.Dir(path), m.Model)
	if _, err := os.Stat(model); err != nil {
		return wakeModel{}, err
	}
	return wakeModel{ID: strings.TrimSuffix(filepath.Base(path), ".json"), Phrase: m.WakeWord, Languages: m.Languages,
		Path: model, Cutoff: mm.Cutoff, Window: mm.Window, Arena: mm.Arena, Step: mm.Step}, nil
}

// wakeConfig is what Home Assistant's configuration request gets: the
// models, and the active wake words that are among them.
func wakeConfig(models []wakeModel, active []string) esphome.VoiceConfig {
	c := esphome.VoiceConfig{Max: settings.MaxWakeWords, Active: []string{}}
	for _, m := range models {
		c.Available = append(c.Available, esphome.WakeWord{ID: m.ID, Phrase: m.Phrase, Languages: m.Languages})
		if slices.Contains(active, m.ID) {
			c.Active = append(c.Active, m.ID)
		}
	}
	return c
}

// helperArgs are the helper's arguments for the active models, none when
// no active wake word has a model. A model whose feature step differs from
// the first one's is left out: the helper takes one step.
func helperArgs(models []wakeModel, active []string, sensitivity string) []string {
	var args []string
	step := 0
	for _, id := range active {
		i := slices.IndexFunc(models, func(m wakeModel) bool { return m.ID == id })
		if i < 0 || step != 0 && models[i].Step != step {
			continue
		}
		m := models[i]
		step = m.Step
		args = append(args, m.Path, strconv.FormatFloat(cutoff(m, sensitivity), 'f', 2, 64), strconv.Itoa(m.Window), strconv.Itoa(m.Arena), strconv.Itoa(m.Step))
	}
	return args
}

// wakeFilesStamp changes with the helper and the models.
func wakeFilesStamp() string {
	return fileStamp(wakeHelperPath) + fileStamp(wakeModelsDir) + fileStamp(addedWakeDir)
}

// reloadWakeModels reads the models after a change of the helper or of the
// models, and makes the helper start again with them.
func reloadWakeModels(h *wakeHelper) []wakeModel {
	models, err := allWakeModels()
	if err != nil {
		log.Printf("wake word: %v", err)
	}
	_, helperErr := os.Stat(wakeHelperPath)
	log.Printf("wake word: %d models in %s and %s, helper %s", len(models), wakeModelsDir, addedWakeDir, map[bool]string{true: "installed", false: "not installed"}[helperErr == nil])
	h.set(nil)
	return models
}

// heard is the active model that the helper names in a detection, by its
// .tflite file; a detection of a helper that ran with other wake words has
// none.
func heard(models []wakeModel, active []string, name string) (wakeModel, bool) {
	for _, m := range models {
		if strings.TrimSuffix(filepath.Base(m.Path), ".tflite") == name && slices.Contains(active, m.ID) {
			return m, true
		}
	}
	return wakeModel{}, false
}

type wakeDetection struct {
	ID          string
	Probability float64
}

// wakeHelper runs the wake word helper while it has arguments, feeds it the
// microphones and passes on what it detects. A helper that exits is started
// again after a pause that doubles up to wakeBackoffMax. The helper dies
// with clockd, also when clockd is killed.
type wakeHelper struct {
	path       string
	want       chan []string
	audio      chan []int16
	detections chan wakeDetection
	quit       chan struct{}
	done       chan struct{}
	running    atomic.Bool
	dropped    atomic.Int64

	mu   sync.Mutex
	args []string
}

type helperProcess struct {
	cmd     *exec.Cmd
	stdin   *os.File
	exited  chan error
	gone    chan struct{}
	started time.Time
}

func newWakeHelper(path string) *wakeHelper {
	return &wakeHelper{path: path, want: make(chan []string, 1), audio: make(chan []int16, wakeAudioBuffer),
		detections: make(chan wakeDetection, 4), quit: make(chan struct{}), done: make(chan struct{})}
}

// set starts the helper with args, or stops it when there are none. Only
// a change of args restarts it.
func (h *wakeHelper) set(args []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if slices.Equal(args, h.args) {
		return
	}
	h.args = args
	replace(h.want, args)
}

// listen passes 32 ms of audio to the helper, or drops it when the helper
// is behind: the microphones never wait for it.
func (h *wakeHelper) listen(chunk []int16) {
	if !h.running.Load() {
		return
	}
	select {
	case h.audio <- slices.Clone(chunk):
	default:
		if h.dropped.Add(1) == 1 {
			log.Printf("wake word: the helper is behind, dropping audio")
		}
	}
}

func (h *wakeHelper) close() {
	close(h.quit)
	<-h.done
}

func (h *wakeHelper) run() {
	defer close(h.done)
	// The helper gets SIGKILL when the thread that started it ends, so all
	// starts happen on this thread, which never ends before clockd.
	runtime.LockOSThread()
	var args []string
	var p *helperProcess
	var retry <-chan time.Time
	backoff := time.Second
	stop := func() {
		if p == nil {
			return
		}
		p.cmd.Process.Kill()
		p.stdin.Close()
		<-p.exited
		h.running.Store(false)
		p = nil
		log.Printf("wake word: helper stopped")
	}
	start := func() {
		var err error
		if p, err = h.start(args); err != nil {
			p = nil
			if errors.Is(err, fs.ErrNotExist) {
				log.Printf("wake word: no helper at %s; the wake word is off", h.path)
				return
			}
			log.Printf("wake word: %v; trying again in %s", err, backoff)
			retry = time.After(backoff)
			backoff = min(2*backoff, wakeBackoffMax)
		}
	}
	for {
		var exited chan error
		if p != nil {
			exited = p.exited
		}
		select {
		case args = <-h.want:
			stop()
			retry, backoff = nil, time.Second
			if len(args) > 0 {
				start()
			}
		case err := <-exited:
			h.running.Store(false)
			if time.Since(p.started) > wakeBackoffMax {
				backoff = time.Second
			}
			p.stdin.Close()
			p = nil
			log.Printf("wake word: helper exited (%v); starting it again in %s", err, backoff)
			retry = time.After(backoff)
			backoff = min(2*backoff, wakeBackoffMax)
		case <-retry:
			retry = nil
			if len(args) > 0 && p == nil {
				start()
			}
		case <-h.quit:
			stop()
			return
		}
	}
}

func (h *wakeHelper) start(args []string) (*helperProcess, error) {
	if _, err := os.Stat(h.path); err != nil {
		return nil, err
	}
	in, stdin, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(h.path, args...)
	cmd.Stdin = in
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	cmd.Stderr = helperLog{}
	stdout, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	in.Close()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	p := &helperProcess{cmd: cmd, stdin: stdin, exited: make(chan error, 1), gone: make(chan struct{}), started: time.Now()}
	h.dropped.Store(0)
	for len(h.audio) > 0 {
		<-h.audio
	}
	go func() {
		h.read(stdout)
		err := cmd.Wait()
		close(p.gone)
		p.exited <- err
	}()
	go func() {
		buf := make([]byte, 2*chunkSamples)
		for {
			var chunk []int16
			select {
			case chunk = <-h.audio:
			case <-p.gone:
				return
			}
			buf = buf[:2*len(chunk)]
			for i, v := range chunk {
				buf[2*i], buf[2*i+1] = byte(v), byte(v>>8)
			}
			if _, err := stdin.Write(buf); err != nil {
				return
			}
		}
	}()
	log.Printf("wake word: helper started: %s", strings.Join(args, " "))
	return p, nil
}

// read passes the helper's detections on; a detection that the main loop
// has not taken within its buffer is dropped.
func (h *wakeHelper) read(stdout io.Reader) {
	lines := bufio.NewScanner(stdout)
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) == 1 && fields[0] == "ready" {
			h.running.Store(true)
			log.Printf("wake word: helper ready")
			continue
		}
		if len(fields) < 2 {
			continue
		}
		p, _ := strconv.ParseFloat(fields[1], 64)
		select {
		case h.detections <- wakeDetection{ID: fields[0], Probability: p}:
		default:
		}
	}
}

type helperLog struct{}

func (helperLog) Write(b []byte) (int, error) {
	for line := range strings.Lines(string(b)) {
		log.Printf("wake word: helper: %s", strings.TrimSpace(line))
	}
	return len(b), nil
}

// wakeBlocked says why a heard wake word starts nothing, or nothing when it
// can start a conversation.
func wakeBlocked(sat *satellite, ringing, muted, echoFree, ready bool) string {
	switch {
	case ringing:
		return "an alarm rings"
	case muted:
		return "the microphones are muted"
	case !echoFree:
		return "the speaker sounds"
	case sat.busy():
		return "a conversation runs"
	case !sat.subscribed:
		return "Home Assistant is not connected"
	case !ready:
		return "the microphones are not ready"
	}
	return ""
}

// wakeWordNote says on the Home Assistant page whether the wake word can
// work, and where it is chosen.
func wakeWordNote() string {
	models, _ := allWakeModels()
	if _, err := os.Stat(wakeHelperPath); err != nil || len(models) == 0 {
		return "The wake word helper is not installed, so the clock does not listen for a wake word. Install clockd-wakeword.tar.gz on the Update page."
	}
	var phrases []string
	for _, m := range models {
		phrases = append(phrases, m.Phrase)
	}
	return "Installed: " + strings.Join(phrases, ", ") + ". Choose up to two wake words, each with its own assistant, on the clock's device page in Home Assistant; the sensitivity and the sound are there and in Settings."
}
