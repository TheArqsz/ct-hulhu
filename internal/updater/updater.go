package updater

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	owner          = "TheArqsz"
	repo           = "ct-hulhu"
	module         = "github.com/TheArqsz/ct-hulhu/cmd/ct-hulhu"
	timeout        = 5 * time.Second
	maxAPIResponse = 2 << 20
	maxBinarySize  = 64 << 20
)

var (
	apiBase    = "https://api.github.com"
	goInstall  = installWithGo
	renameFile = os.Rename
	executable = func() (string, error) {
		p, err := os.Executable()
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(p)
	}
)

var httpClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("too many redirects")
		}
		return nil
	},
}

type githubRelease struct {
	TagName string  `json:"tag_name"`
	Assets  []asset `json:"assets"`
}

type asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func GetLatestVersion(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	url := fmt.Sprintf("%s/repos/%s/%s/releases/latest", apiBase, owner, repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "ct-hulhu-updater")

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub API returned %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponse))
	if err != nil {
		return "", err
	}

	var release githubRelease
	if err := json.Unmarshal(body, &release); err != nil {
		return "", err
	}

	return strings.TrimPrefix(release.TagName, "v"), nil
}

func IsNewer(current, remote string) bool {
	cur := parseVersion(current)
	rem := parseVersion(remote)

	for i := range 3 {
		switch {
		case rem[i] > cur[i]:
			return true
		case rem[i] < cur[i]:
			return false
		}
	}
	return false
}

func parseVersion(v string) [3]int {
	var result [3]int
	cleaned := strings.TrimLeft(v, "v")
	for i, p := range strings.SplitN(cleaned, ".", 3) {
		_, _ = fmt.Sscanf(p, "%d", &result[i])
	}
	return result
}

func Update(ctx context.Context, currentVersion string) error {
	currentVersion = strings.TrimPrefix(currentVersion, "v")
	fmt.Fprintf(os.Stderr, "checking for updates...\n")

	latest, err := GetLatestVersion(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "version check failed: %v\n", err)
		return fallbackInstall(ctx, module+"@latest")
	}

	if !IsNewer(currentVersion, latest) {
		fmt.Fprintf(os.Stderr, "already at latest version v%s\n", currentVersion)
		return nil
	}

	fmt.Fprintf(os.Stderr, "updating v%s -> v%s\n", currentVersion, latest)

	err = downloadBinary(ctx, latest)
	if err == nil {
		fmt.Fprintf(os.Stderr, "updated to v%s\n", latest)
		return nil
	}
	if errors.Is(err, errChecksumMismatch) {
		return err
	}

	fmt.Fprintf(os.Stderr, "download failed: %v\n", err)
	return fallbackInstall(ctx, module+"@v"+latest)
}

func downloadBinary(ctx context.Context, version string) error {
	url := fmt.Sprintf("%s/repos/%s/%s/releases/tags/v%s", apiBase, owner, repo, version)

	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "ct-hulhu-updater")

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("release not found")
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponse))
	if err != nil {
		return err
	}

	var release githubRelease
	if err := json.Unmarshal(body, &release); err != nil {
		return err
	}

	ext := ".tar.gz"
	if runtime.GOOS == "windows" {
		ext = ".zip"
	}
	binaryAssetName := fmt.Sprintf("%s_%s_%s_%s%s", repo, version, runtime.GOOS, runtime.GOARCH, ext)
	var downloadURL string
	var checksumURL string
	for _, a := range release.Assets {
		if a.Name == binaryAssetName {
			downloadURL = a.BrowserDownloadURL
		}
		if a.Name == "checksums.txt" {
			checksumURL = a.BrowserDownloadURL
		}
	}

	if downloadURL == "" {
		return fmt.Errorf("no binary %s in release", binaryAssetName)
	}

	if checksumURL == "" {
		return fmt.Errorf("release missing checksums.txt, refusing to install unverified binary")
	}
	expectedHash, err := fetchExpectedChecksum(ctx, checksumURL, binaryAssetName)
	if err != nil {
		return fmt.Errorf("fetching checksums: %w", err)
	}

	binReq, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return err
	}

	binResp, err := httpClient.Do(binReq)
	if err != nil {
		return err
	}
	defer binResp.Body.Close()

	if binResp.StatusCode != http.StatusOK {
		return fmt.Errorf("archive download returned HTTP %d", binResp.StatusCode)
	}

	execPath, err := executable()
	if err != nil {
		return err
	}

	hasher := sha256.New()
	limited := io.LimitReader(binResp.Body, maxBinarySize)
	archiveData, err := io.ReadAll(io.TeeReader(limited, hasher))
	if err != nil {
		return err
	}

	gotHash := hex.EncodeToString(hasher.Sum(nil))
	if gotHash != expectedHash {
		return fmt.Errorf("%w: expected %s, got %s", errChecksumMismatch, expectedHash, gotHash)
	}

	binaryName := "ct-hulhu"
	if runtime.GOOS == "windows" {
		binaryName = "ct-hulhu.exe"
	}

	var binaryData []byte
	if strings.HasSuffix(binaryAssetName, ".tar.gz") {
		binaryData, err = extractFromTarGz(archiveData, binaryName)
	} else if strings.HasSuffix(binaryAssetName, ".zip") {
		binaryData, err = extractFromZip(archiveData, binaryName)
	} else {
		return fmt.Errorf("unsupported archive format: %s", binaryAssetName)
	}
	if err != nil {
		return fmt.Errorf("extracting binary: %w", err)
	}

	tmpPath := execPath + ".tmp"
	defer func() { _ = os.Remove(tmpPath) }()
	if err := os.WriteFile(tmpPath, binaryData, 0o755); err != nil {
		return err
	}

	// Windows cannot overwrite a running exe but can rename it aside.
	oldPath := execPath + ".old"
	_ = os.Remove(oldPath)
	if err := renameFile(execPath, oldPath); err != nil {
		return err
	}
	if err := renameFile(tmpPath, execPath); err != nil {
		_ = renameFile(oldPath, execPath)
		return err
	}
	_ = os.Remove(oldPath)
	return nil
}

func extractFromTarGz(data []byte, binaryName string) ([]byte, error) {
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if filepath.Base(hdr.Name) == binaryName && hdr.Typeflag == tar.TypeReg {
			return io.ReadAll(io.LimitReader(tr, maxBinarySize))
		}
	}
	return nil, fmt.Errorf("binary %s not found in archive", binaryName)
}

func extractFromZip(data []byte, binaryName string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}

	for _, f := range zr.File {
		if filepath.Base(f.Name) == binaryName && !f.FileInfo().IsDir() {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, maxBinarySize))
		}
	}
	return nil, fmt.Errorf("binary %s not found in archive", binaryName)
}

func fetchExpectedChecksum(ctx context.Context, checksumURL, assetName string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "ct-hulhu-updater")

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("checksums file returned HTTP %d", resp.StatusCode)
	}

	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 2 && fields[1] == assetName {
			return fields[0], nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}

	return "", fmt.Errorf("no checksum found for %s", assetName)
}

var errChecksumMismatch = errors.New("checksum mismatch")

// fallbackInstall builds pkg with go install and succeeds only if the running
// program is the file that was installed over.
func fallbackInstall(ctx context.Context, pkg string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}

	running, err := executable()
	if err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "downloading via go install...\n")
	installed, err := goInstall(ctx, pkg)
	if err != nil {
		return err
	}

	runStat, err := os.Stat(running)
	if err != nil {
		return err
	}
	instStat, err := os.Stat(installed)
	if err != nil {
		return err
	}
	if !os.SameFile(runStat, instStat) {
		return fmt.Errorf("go install wrote %s, but the program that was run (%s) was not updated", installed, running)
	}

	fmt.Fprintf(os.Stderr, "updated successfully\n")
	return nil
}

func installWithGo(ctx context.Context, pkg string) (string, error) {
	goPath, err := exec.LookPath("go")
	if err != nil {
		return "", fmt.Errorf("go not found in PATH - install manually from GitHub releases")
	}

	cmd := exec.CommandContext(ctx, goPath, "install", pkg)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("go install failed: %w", err)
	}

	gobin, err := goEnv(ctx, goPath, "GOBIN")
	if err != nil {
		return "", err
	}
	dir := gobin
	if dir == "" {
		gopath, err := goEnv(ctx, goPath, "GOPATH")
		if err != nil {
			return "", err
		}
		first, _, _ := strings.Cut(gopath, string(filepath.ListSeparator))
		dir = filepath.Join(first, "bin")
	}

	name := "ct-hulhu"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(dir, name), nil
}

func goEnv(ctx context.Context, goPath, key string) (string, error) {
	out, err := exec.CommandContext(ctx, goPath, "env", key).Output()
	if err != nil {
		return "", fmt.Errorf("go env %s: %w", key, err)
	}
	return strings.TrimSpace(string(out)), nil
}
