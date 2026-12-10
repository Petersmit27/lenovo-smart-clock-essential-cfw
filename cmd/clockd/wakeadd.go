package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"smart-clock-cfw/internal/esphome"
	"smart-clock-cfw/internal/settings"
)

// addedWakeDir holds the wake words added on the web page or fetched from
// Home Assistant, apart from the helper's archive, which replaces its own
// models directory.
var addedWakeDir = "/data/cfw/wake-words"

const (
	maxWakeManifest = 64 << 10
	maxWakeModel    = 1 << 20
	wakeStep        = 10
)

var (
	wakeID     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	addingWake sync.Mutex
)

// allWakeModels are the archive's models and the added ones; an added one
// with the id or the phrase of another is left out.
func allWakeModels() ([]wakeModel, error) {
	models, err := loadWakeModels(wakeModelsDir)
	added, addedErr := loadWakeModels(addedWakeDir)
	err = errors.Join(err, addedErr)
	for _, m := range added {
		if i := slices.IndexFunc(models, func(o wakeModel) bool { return o.ID == m.ID || strings.EqualFold(o.Phrase, m.Phrase) }); i >= 0 {
			err = errors.Join(err, fmt.Errorf("%s.json: left out, %s has the same id or phrase", m.ID, models[i].ID))
			continue
		}
		models = append(models, m)
	}
	return models, err
}

// addWakeWord checks a model with its manifest, also by loading it in the
// helper, and puts it in addedWakeDir as id.json and id.tflite. It replaces
// no installed wake word, and none with the same phrase.
func addWakeWord(ctx context.Context, id string, manifest, model []byte) error {
	addingWake.Lock()
	defer addingWake.Unlock()
	if !wakeID.MatchString(id) {
		return fmt.Errorf("%q cannot be a wake word id: use letters, digits, _, - and . only", id)
	}
	var fields map[string]any
	if err := json.Unmarshal(manifest, &fields); err != nil {
		return fmt.Errorf("the manifest: %v", err)
	}
	if fields == nil {
		return errors.New("the manifest is not a JSON object")
	}
	fields["model"] = id + ".tflite"
	manifest, _ = json.MarshalIndent(fields, "", "  ")
	if err := os.MkdirAll(addedWakeDir, 0o755); err != nil {
		return err
	}
	stages := filepath.Join(filepath.Dir(addedWakeDir), ".wake-add")
	left, _ := filepath.Glob(stages + "*")
	for _, dir := range left {
		os.RemoveAll(dir)
	}
	stage, err := os.MkdirTemp(filepath.Dir(addedWakeDir), filepath.Base(stages))
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := writeSynced(filepath.Join(stage, id+".tflite"), model); err != nil {
		return err
	}
	if err := writeSynced(filepath.Join(stage, id+".json"), manifest); err != nil {
		return err
	}
	m, err := loadWakeModel(filepath.Join(stage, id+".json"))
	if err != nil {
		return err
	}
	if m.Step != wakeStep {
		return fmt.Errorf("feature step %d ms; the clock takes only models with %d ms, as all version 2 models have", m.Step, wakeStep)
	}
	installed, _ := allWakeModels()
	if i := slices.IndexFunc(installed, func(o wakeModel) bool { return o.ID == id || strings.EqualFold(o.Phrase, m.Phrase) }); i >= 0 {
		return fmt.Errorf("%s (%s) is installed already: give the wake word another file name and phrase, or remove the installed one first", installed[i].ID, installed[i].Phrase)
	}
	if err := testWakeModel(ctx, m); err != nil {
		return err
	}
	for _, ext := range []string{".tflite", ".json"} {
		if err := os.Rename(filepath.Join(stage, id+ext), filepath.Join(addedWakeDir, id+ext)); err != nil {
			os.Remove(filepath.Join(addedWakeDir, id+".tflite"))
			return err
		}
	}
	syscall.Sync()
	return nil
}

func writeSynced(name string, data []byte) error {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// testWakeModel loads the model in the helper, which says ready and exits
// at the end of its empty input.
func testWakeModel(ctx context.Context, m wakeModel) error {
	if _, err := os.Stat(wakeHelperPath); err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, wakeHelperPath, helperArgs([]wakeModel{m}, []string{m.ID}, settings.Sensitivities[0])...)
	cmd.WaitDelay = time.Second
	var out, stderr firstBytes
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	if !strings.HasPrefix(string(out), "ready\n") {
		return fmt.Errorf("the wake word helper cannot load the model (%v) %s", err, strings.TrimSpace(string(stderr)))
	}
	return nil
}

type firstBytes []byte

func (b *firstBytes) Write(p []byte) (int, error) {
	*b = append(*b, p[:min(len(p), max(0, 1024-len(*b)))]...)
	return len(p), nil
}

// removeWakeWord removes an added wake word.
func removeWakeWord(id string) error {
	addingWake.Lock()
	defer addingWake.Unlock()
	if !wakeID.MatchString(id) {
		return fmt.Errorf("no added wake word %q", id)
	}
	if err := os.Remove(filepath.Join(addedWakeDir, id+".json")); err != nil {
		return fmt.Errorf("no added wake word %q", id)
	}
	err := os.Remove(filepath.Join(addedWakeDir, id+".tflite"))
	syscall.Sync()
	return err
}

// fetchWakeWord downloads a wake word that Home Assistant offers and the
// clock does not have: its manifest at w.URL, and the model next to it,
// named as Home Assistant names it, id.tflite. Whatever host the URL names,
// the connections go to from, Home Assistant's address. Redirects are
// refused.
func fetchWakeWord(ctx context.Context, w esphome.ExternalWakeWord, from netip.Addr) error {
	if models, _ := allWakeModels(); slices.ContainsFunc(models, func(m wakeModel) bool { return m.ID == w.ID }) {
		return nil
	}
	if w.Size < 1 || w.Size > maxWakeModel {
		return fmt.Errorf("the model has %d bytes; the clock takes up to %d", w.Size, maxWakeModel)
	}
	u, err := url.Parse(w.URL)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || !strings.HasSuffix(u.Path, ".json") {
		return fmt.Errorf("cannot use the URL %q", w.URL)
	}
	client := &http.Client{
		Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(from.String(), port))
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirected") },
	}
	defer client.CloseIdleConnections()
	manifest, err := fetchFile(ctx, client, u.String(), maxWakeManifest)
	if err != nil {
		return err
	}
	modelURL := *u
	modelURL.Path, modelURL.RawPath = strings.TrimSuffix(u.Path, ".json")+".tflite", ""
	model, err := fetchFile(ctx, client, modelURL.String(), w.Size)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(model)
	if int64(len(model)) != w.Size || !strings.EqualFold(hex.EncodeToString(sum[:]), w.Hash) {
		return fmt.Errorf("%s has %d bytes and SHA-256 %x, not the %d bytes and %s Home Assistant gave", modelURL.String(), len(model), sum, w.Size, w.Hash)
	}
	if err := addWakeWord(ctx, w.ID, manifest, model); err != nil {
		return err
	}
	log.Printf("wake word: %s (%s) downloaded from %s, %d bytes, SHA-256 %x", w.ID, w.Phrase, from, len(model), sum)
	return nil
}

func fetchFile(ctx context.Context, client *http.Client, u string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", u, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("%s: larger than %d bytes", u, limit)
	}
	return data, err
}

func (w *webUI) addWakeWordForm(r *http.Request) []string {
	if err := r.ParseMultipartForm(2 * maxWakeModel); err != nil {
		return []string{err.Error()}
	}
	read := func(name string, limit int64) ([]byte, string, error) {
		f, h, err := r.FormFile(name)
		if err != nil {
			return nil, "", fmt.Errorf("no %s file in the form", name)
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, limit+1))
		if err == nil && int64(len(data)) > limit {
			err = fmt.Errorf("%s is larger than %d bytes", h.Filename, limit)
		}
		return data, filepath.Base(h.Filename), err
	}
	manifest, name, err := read("manifest", maxWakeManifest)
	var model []byte
	if err == nil {
		model, _, err = read("model", maxWakeModel)
	}
	if err == nil && !strings.HasSuffix(name, ".json") {
		err = fmt.Errorf("%s is not a .json manifest", name)
	}
	id := strings.TrimSuffix(name, ".json")
	if err == nil {
		err = addWakeWord(r.Context(), id, manifest, model)
	}
	if err != nil {
		return []string{err.Error()}
	}
	log.Printf("wake word: %s added in the web UI", id)
	return nil
}

// removeWakeWordForm removes an added wake word, also from the active
// ones, but not one that Home Assistant shows as active while it is
// connected: its select would not learn of it.
func (w *webUI) removeWakeWordForm(id string) []string {
	added, _ := loadWakeModels(addedWakeDir)
	if !slices.ContainsFunc(added, func(m wakeModel) bool { return m.ID == id }) {
		return []string{fmt.Sprintf("no added wake word %q", id)}
	}
	active := slices.Contains(w.status.Load().Settings.WakeWords, id)
	if active && len(w.ha.view().Clients) > 0 {
		return []string{"Home Assistant listens for this wake word: choose another one on the clock's device page in Home Assistant first."}
	}
	if err := removeWakeWord(id); err != nil {
		return []string{err.Error()}
	}
	log.Printf("wake word: %s removed in the web UI", id)
	if !active {
		return nil
	}
	return w.apply(request{change: func(s settings.Settings) (settings.Settings, []string) {
		s.WakeWords = slices.DeleteFunc(slices.Clone(s.WakeWords), func(a string) bool { return a == id })
		return s, nil
	}})
}
