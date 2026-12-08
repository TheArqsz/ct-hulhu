package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

type fakeAsset struct {
	name   string
	body   []byte
	sum    string // checksums.txt value; empty means sha256 of body
	status int    // HTTP status when served; zero means 200
}

// serveRelease serves a fake release for version with the given assets and a
// generated checksums.txt. It points apiBase and executable at test doubles and
// returns the path the running binary is replaced at.
func serveRelease(t *testing.T, version string, assets ...fakeAsset) string {
	t.Helper()
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	rel := githubRelease{TagName: "v" + version}
	var sums strings.Builder
	for _, a := range assets {
		sum := a.sum
		if sum == "" {
			h := sha256.Sum256(a.body)
			sum = hex.EncodeToString(h[:])
		}
		fmt.Fprintf(&sums, "%s  %s\n", sum, a.name)
		status := a.status
		if status == 0 {
			status = http.StatusOK
		}
		mux.HandleFunc("/dl/"+a.name, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			w.Write(a.body)
		})
		rel.Assets = append(rel.Assets, asset{Name: a.name, BrowserDownloadURL: srv.URL + "/dl/" + a.name})
	}
	sumsBody := sums.String()
	mux.HandleFunc("/dl/checksums.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(sumsBody))
	})
	rel.Assets = append(rel.Assets, asset{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/dl/checksums.txt"})

	body, err := json.Marshal(rel)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"latest", "tags/v" + version} {
		mux.HandleFunc("/repos/"+owner+"/"+repo+"/releases/"+p, func(w http.ResponseWriter, r *http.Request) {
			w.Write(body)
		})
	}

	execPath := filepath.Join(t.TempDir(), "ct-hulhu")
	if err := os.WriteFile(execPath, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	prevAPI, prevExec, prevInstall := apiBase, executable, goInstall
	apiBase = srv.URL
	executable = func() (string, error) { return execPath, nil }
	goInstall = func(ctx context.Context, pkg string) (string, error) {
		t.Errorf("unexpected go install %s", pkg)
		return "", errors.New("unexpected go install")
	}
	t.Cleanup(func() { apiBase, executable, goInstall = prevAPI, prevExec, prevInstall })
	return execPath
}

// stubInstall replaces goInstall for the rest of the test and records the package it was asked for.
func stubInstall(t *testing.T, installed string) *[]string {
	t.Helper()
	var pkgs []string
	prev := goInstall
	goInstall = func(ctx context.Context, pkg string) (string, error) {
		pkgs = append(pkgs, pkg)
		return installed, nil
	}
	t.Cleanup(func() { goInstall = prev })
	return &pkgs
}

func archiveName(version string) string {
	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("%s_%s_%s_%s%s", repo, version, runtime.GOOS, runtime.GOARCH, ext)
}

func TestUpdateChecksumMismatchDoesNotFallBack(t *testing.T) {
	archive := fakeAsset{
		name: archiveName("1.0.0"),
		body: makeTarGz(t, map[string][]byte{"ct-hulhu": []byte("new")}),
		sum:  strings.Repeat("0", 64),
	}
	serveRelease(t, "1.0.0", archive)
	pkgs := stubInstall(t, "")

	err := Update(context.Background(), "0.0.1")
	if !errors.Is(err, errChecksumMismatch) {
		t.Fatalf("Update error = %v, want errChecksumMismatch", err)
	}
	if len(*pkgs) != 0 {
		t.Errorf("go install called for %v after checksum mismatch", *pkgs)
	}
}

func TestUpdateFallbackOutcomes(t *testing.T) {
	tests := []struct {
		name        string
		cancelled   bool
		overRunning bool
		wantErr     bool
		wantInstall bool
	}{
		{name: "installed over running program", overRunning: true, wantInstall: true},
		{name: "installed elsewhere is an error", wantErr: true, wantInstall: true},
		{name: "cancelled context does not install", cancelled: true, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// A 404 archive whose checksum cannot match, so the download fails
			// as an ordinary error and the fallback runs.
			execPath := serveRelease(t, "1.0.0", fakeAsset{
				name:   archiveName("1.0.0"),
				sum:    strings.Repeat("0", 64),
				status: http.StatusNotFound,
			})
			other := filepath.Join(t.TempDir(), "ct-hulhu")
			if err := os.WriteFile(other, []byte("x"), 0o755); err != nil {
				t.Fatal(err)
			}
			installed := other
			if tt.overRunning {
				installed = execPath
			}
			pkgs := stubInstall(t, installed)

			ctx := context.Background()
			if tt.cancelled {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			err := Update(ctx, "0.0.1")
			if (err != nil) != tt.wantErr {
				t.Errorf("Update error = %v, wantErr %v", err, tt.wantErr)
			}
			var want []string
			if tt.wantInstall {
				want = []string{module + "@v1.0.0"}
			}
			if !slices.Equal(*pkgs, want) {
				t.Errorf("go install called with %v, want %v", *pkgs, want)
			}
		})
	}
}

func TestUpdateVersionCheckFailureFallsBackToLatest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	prevAPI, prevExec := apiBase, executable
	apiBase = srv.URL
	executable = func() (string, error) { return filepath.Join(t.TempDir(), "ct-hulhu"), nil }
	t.Cleanup(func() { apiBase, executable = prevAPI, prevExec })
	pkgs := stubInstall(t, "")

	_ = Update(context.Background(), "0.0.1")
	if want := []string{module + "@latest"}; !slices.Equal(*pkgs, want) {
		t.Errorf("go install called with %v, want %v", *pkgs, want)
	}
}

func TestParseVersion(t *testing.T) {
	tests := []struct {
		input string
		want  [3]int
	}{
		{"1.2.3", [3]int{1, 2, 3}},
		{"v1.2.3", [3]int{1, 2, 3}},
		{"0.1.0", [3]int{0, 1, 0}},
		{"10.20.30", [3]int{10, 20, 30}},
		{"dev", [3]int{0, 0, 0}},
		{"", [3]int{0, 0, 0}},
		{"1.0", [3]int{1, 0, 0}},
		{"1", [3]int{1, 0, 0}},
		{"vv0.1.1", [3]int{0, 1, 1}},
	}

	for _, tt := range tests {
		got := parseVersion(tt.input)
		if got != tt.want {
			t.Errorf("parseVersion(%q) = %v, want %v", tt.input, got, tt.want)
		}
	}
}

func TestIsNewer(t *testing.T) {
	tests := []struct {
		current string
		remote  string
		want    bool
	}{
		{"0.1.0", "0.2.0", true},
		{"0.1.0", "0.1.1", true},
		{"0.1.0", "1.0.0", true},
		{"0.2.0", "0.1.0", false},
		{"0.1.0", "0.1.0", false},
		{"1.0.0", "0.9.9", false},
		{"dev", "0.1.0", true},
		{"0.1.0", "dev", false},
	}

	for _, tt := range tests {
		got := IsNewer(tt.current, tt.remote)
		if got != tt.want {
			t.Errorf("IsNewer(%q, %q) = %v, want %v", tt.current, tt.remote, got, tt.want)
		}
	}
}

func TestFetchExpectedChecksum(t *testing.T) {
	const checksumBody = `abc123def456  ct-hulhu_1.0.0_linux_amd64.tar.gz
fedcba987654  ct-hulhu_1.0.0_darwin_arm64.tar.gz
`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(checksumBody))
	}))
	defer srv.Close()

	tests := []struct {
		asset   string
		want    string
		wantErr bool
	}{
		{"ct-hulhu_1.0.0_linux_amd64.tar.gz", "abc123def456", false},
		{"ct-hulhu_1.0.0_darwin_arm64.tar.gz", "fedcba987654", false},
		{"ct-hulhu_1.0.0_windows_amd64.zip", "", true},
	}

	for _, tt := range tests {
		got, err := fetchExpectedChecksum(context.Background(), srv.URL, tt.asset)
		if tt.wantErr {
			if err == nil {
				t.Errorf("fetchExpectedChecksum(%q) expected error, got %q", tt.asset, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("fetchExpectedChecksum(%q) unexpected error: %v", tt.asset, err)
			continue
		}
		if got != tt.want {
			t.Errorf("fetchExpectedChecksum(%q) = %q, want %q", tt.asset, got, tt.want)
		}
	}
}

func makeTarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for name, content := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o755,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	gw.Close()
	return buf.Bytes()
}

func makeZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	zw.Close()
	return buf.Bytes()
}

func TestExtractFromTarGz(t *testing.T) {
	payload := []byte("fake-binary-content")
	archive := makeTarGz(t, map[string][]byte{"ct-hulhu": payload})

	got, err := extractFromTarGz(archive, "ct-hulhu")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Errorf("got %q, want %q", got, payload)
	}
}

func TestExtractFromTarGzNestedPath(t *testing.T) {
	payload := []byte("nested-binary")
	archive := makeTarGz(t, map[string][]byte{"ct-hulhu_0.4.0_linux_amd64/ct-hulhu": payload})

	got, err := extractFromTarGz(archive, "ct-hulhu")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Errorf("got %q, want %q", got, payload)
	}
}

func TestExtractFromTarGzNotFound(t *testing.T) {
	archive := makeTarGz(t, map[string][]byte{"other-file": []byte("data")})

	_, err := extractFromTarGz(archive, "ct-hulhu")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestExtractFromZip(t *testing.T) {
	payload := []byte("fake-windows-binary")
	archive := makeZip(t, map[string][]byte{"ct-hulhu.exe": payload})

	got, err := extractFromZip(archive, "ct-hulhu.exe")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Errorf("got %q, want %q", got, payload)
	}
}

func TestExtractFromZipNotFound(t *testing.T) {
	archive := makeZip(t, map[string][]byte{"other.exe": []byte("data")})

	_, err := extractFromZip(archive, "ct-hulhu.exe")
	if err == nil {
		t.Fatal("expected error, got nil")
	}
}

func TestFetchExpectedChecksumServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	_, err := fetchExpectedChecksum(context.Background(), srv.URL, "anything.tar.gz")
	if err == nil {
		t.Error("expected error for HTTP 404, got nil")
	}
}

func TestIsNewer_DevVersion(t *testing.T) {
	if !IsNewer("dev", "0.0.1") {
		t.Error("dev should be older than 0.0.1")
	}
	if IsNewer("1.0.0", "1.0.0") {
		t.Error("same version should not be newer")
	}
}

func TestIsNewer_EqualVersionsMixedPrefixes(t *testing.T) {
	tests := []struct {
		name    string
		current string
		remote  string
	}{
		{name: "both bare", current: "1.2.3", remote: "1.2.3"},
		{name: "current v prefixed", current: "v1.2.3", remote: "1.2.3"},
		{name: "remote v prefixed", current: "1.2.3", remote: "v1.2.3"},
		{name: "both v prefixed", current: "v1.2.3", remote: "v1.2.3"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if IsNewer(tt.current, tt.remote) {
				t.Errorf("IsNewer(%q, %q) = true, want false", tt.current, tt.remote)
			}
		})
	}
}

func TestParseVersion_Edge(t *testing.T) {
	v := parseVersion("v1.2.3-rc1")
	if v[0] != 1 || v[1] != 2 {
		t.Errorf("expected major=1 minor=2, got %v", v)
	}
}

func TestVersionDisplayFormat_NoDoubleV(t *testing.T) {
	tests := []struct {
		name    string
		current string
		remote  string
	}{
		{"bare versions", "0.1.1", "0.1.2"},
		{"v-prefixed input to IsNewer", "v0.1.1", "0.1.2"},
		{"both v-prefixed", "v0.1.1", "v0.1.2"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !IsNewer(tt.current, tt.remote) {
				t.Errorf("IsNewer(%q, %q) = false, want true", tt.current, tt.remote)
			}
		})
	}

	tag := "v0.3.1"
	got := strings.TrimPrefix(tag, "v")
	if got != "0.3.1" {
		t.Errorf("TrimPrefix(%q, \"v\") = %q, want \"0.3.1\"", tag, got)
	}

	tag = "0.3.1"
	got = strings.TrimPrefix(tag, "v")
	if got != "0.3.1" {
		t.Errorf("TrimPrefix(%q, \"v\") = %q, want \"0.3.1\"", tag, got)
	}
}

func TestDownloadBinaryPicksExactArchiveName(t *testing.T) {
	ext, makeArchive := ".tar.gz", func(files map[string][]byte) []byte { return makeTarGz(t, files) }
	if runtime.GOOS == "windows" {
		ext, makeArchive = ".zip", func(files map[string][]byte) []byte { return makeZip(t, files) }
	}
	bin := "ct-hulhu"
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	target := runtime.GOOS + "_" + runtime.GOARCH
	name := "ct-hulhu_1.0.0_" + target + ext
	decoyName := "ct-hulhu_1.0.0_" + target + "_debug" + ext

	execPath := serveRelease(t, "1.0.0",
		fakeAsset{name: name, body: makeArchive(map[string][]byte{bin: []byte("real")})},
		fakeAsset{name: decoyName, body: makeArchive(map[string][]byte{bin: []byte("decoy")})},
	)

	if err := downloadBinary(context.Background(), "1.0.0"); err != nil {
		t.Fatalf("downloadBinary: %v", err)
	}
	got, err := os.ReadFile(execPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "real" {
		t.Errorf("installed %q, want %q", got, "real")
	}
}

func currentArchive(t *testing.T, version, body string) fakeAsset {
	t.Helper()
	bin, archive := "ct-hulhu", makeTarGz
	if runtime.GOOS == "windows" {
		bin, archive = "ct-hulhu.exe", makeZip
	}
	return fakeAsset{
		name: archiveName(version),
		body: archive(t, map[string][]byte{bin: []byte(body)}),
	}
}

func TestDownloadBinaryReplacesBinaryWithoutLeftovers(t *testing.T) {
	execPath := serveRelease(t, "1.0.0", currentArchive(t, "1.0.0", "new"))
	if err := os.WriteFile(execPath+".old", []byte("stale"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := downloadBinary(context.Background(), "1.0.0"); err != nil {
		t.Fatalf("downloadBinary: %v", err)
	}
	got, err := os.ReadFile(execPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Errorf("installed %q, want %q", got, "new")
	}
	for _, suffix := range []string{".old", ".tmp"} {
		if _, err := os.Stat(execPath + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s left behind: stat error %v", suffix, err)
		}
	}
}

func TestDownloadBinaryRestoresOriginalWhenSwapFails(t *testing.T) {
	execPath := serveRelease(t, "1.0.0", currentArchive(t, "1.0.0", "new"))
	prev := renameFile
	renameFile = func(oldpath, newpath string) error {
		if oldpath == execPath+".tmp" {
			return errors.New("injected failure")
		}
		return os.Rename(oldpath, newpath)
	}
	t.Cleanup(func() { renameFile = prev })

	if err := downloadBinary(context.Background(), "1.0.0"); err == nil {
		t.Fatal("downloadBinary succeeded, want error")
	}
	got, err := os.ReadFile(execPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old" {
		t.Errorf("binary is %q after failed swap, want original %q", got, "old")
	}
	if _, err := os.Stat(execPath + ".old"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".old left behind: stat error %v", err)
	}
}
