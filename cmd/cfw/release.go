package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// releaseURL is the download folder of the release that holds SHA256SUMS,
// set with -ldflags "-X main.releaseURL=..." or the -release flag.
var (
	releaseURL string
	version    = "dev"
)

const maxDownload = 64 << 20

var httpClient = &http.Client{Timeout: 5 * time.Minute}

var errNoRelease = errors.New("no release to download from")

func isURL(s string) bool {
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")
}

// releaseFile gets one file of the release, from the server or from a
// folder that the -release flag names, checked against the release's
// SHA256SUMS. A download goes into dir.
func releaseFile(name, dir string) (string, error) {
	switch {
	case releaseURL == "":
		return "", errNoRelease
	case isURL(releaseURL):
		return download(strings.TrimSuffix(releaseURL, "/")+"/"+name, dir)
	}
	file := filepath.Join(releaseURL, name)
	sums, err := os.ReadFile(filepath.Join(releaseURL, "SHA256SUMS"))
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	return file, checkSum(sums, name, data)
}

// download fetches url into dir and checks it against the SHA256SUMS file
// in the same folder on the server.
func download(url, dir string) (string, error) {
	name := path.Base(url)
	sums, err := fetch(strings.TrimSuffix(url, name)+"SHA256SUMS", 1<<20)
	if err != nil {
		return "", err
	}
	fmt.Printf("downloading %s\n", url)
	data, err := fetch(url, maxDownload)
	if err != nil {
		return "", err
	}
	if err := checkSum(sums, name, data); err != nil {
		return "", fmt.Errorf("%s: %w", url, err)
	}
	file := filepath.Join(dir, filepath.Base(name))
	return file, os.WriteFile(file, data, 0o644)
}

func fetch(url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(interruptCtx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		if interrupted.Load() {
			err = errInterrupted
		}
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusUnauthorized, http.StatusForbidden:
		return nil, fmt.Errorf("%s: %s. The release does not exist, or the project's release page needs a login. Download the files in a browser into one folder and give it with -release <folder>, or give the archive's path", url, resp.Status)
	default:
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil && interrupted.Load() {
		err = errInterrupted
	}
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("%s: larger than %d MB", url, limit>>20)
	}
	return data, err
}

func checkSum(sums []byte, name string, data []byte) error {
	s := bufio.NewScanner(bytes.NewReader(sums))
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != name {
			continue
		}
		if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != strings.ToLower(fields[0]) {
			return fmt.Errorf("the SHA-256 of %s differs from the one in SHA256SUMS: the file is incomplete or not the published one", name)
		}
		return nil
	}
	return fmt.Errorf("SHA256SUMS has no line for %s", name)
}
