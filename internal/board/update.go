package board

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const releaseBaseURL = "https://github.com"

func runUpdate(args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	repo := fs.String("repo", "", "path to local board repository (builds with go install)")
	releaseRepo := fs.String("release-repo", "", "GitHub owner/repo for releases (default: "+defaultReleaseRepo+")")
	noVerify := fs.Bool("no-verify", false, "skip SHA-256 verification against the release's checksums.txt (unsafe)")
	force := fs.Bool("force", false, "download even when already on the latest version")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("usage: board update [--repo /path/to/board] [--release-repo owner/repo] [--no-verify] [--force]")
	}

	// Local repo only when explicitly requested (for contributors testing)
	if p := strings.TrimSpace(*repo); p != "" {
		repoPath, err := validateRepoPath(p)
		if err != nil {
			return err
		}
		return installFromRepo(repoPath)
	}

	rRepo, err := resolveReleaseRepo(*releaseRepo)
	if err != nil {
		return err
	}
	asset := releaseAssetName()
	if *noVerify {
		fmt.Fprintln(os.Stderr, "warning: --no-verify set; the downloaded binary will not be checksum-verified")
	}
	res, err := downloadReleaseAsset(releaseBaseURL, rRepo, asset, downloadOptions{verify: !*noVerify, currentVersion: Version, force: *force})
	if err != nil {
		return err
	}
	if res.upToDate {
		fmt.Printf("board is already up to date (%s)\n", res.version)
		return nil
	}
	if res.version != "" {
		fmt.Printf("updated board to %s from %s (%s)\n", res.version, rRepo, asset)
	} else {
		fmt.Printf("updated board executable from release %s (%s)\n", rRepo, asset)
	}
	return nil
}

func installFromRepo(repoPath string) error {
	cmd := exec.Command("go", "install", "./cmd/board")
	cmd.Dir = repoPath
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("update failed: %w", err)
	}
	fmt.Printf("updated board executable from %s\n", repoPath)
	return nil
}

const defaultReleaseRepo = "SimonJTurner/board"

// resolveReleaseRepo picks the release repo from the flag, then
// BOARD_RELEASE_REPO, then the default. It deliberately never looks at the
// current directory's git remote: running "board update" inside some other
// repository must not install that repository's binaries.
func resolveReleaseRepo(explicit string) (string, error) {
	for _, candidate := range []string{explicit, os.Getenv("BOARD_RELEASE_REPO")} {
		repo, err := normalizeReleaseRepo(candidate)
		if err != nil {
			return "", err
		}
		if repo != "" {
			return repo, nil
		}
	}
	return defaultReleaseRepo, nil
}

func normalizeReleaseRepo(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	value = strings.TrimSuffix(value, ".git")
	if strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "http://") {
		parts := strings.Split(value, "/")
		value = strings.Join(parts[len(parts)-2:], "/")
	}
	if strings.HasPrefix(value, "git@") {
		if idx := strings.Index(value, ":"); idx != -1 {
			value = value[idx+1:]
		}
	}
	if value == "" || strings.Count(value, "/") != 1 {
		return "", fmt.Errorf("release repo must be owner/repo (got %q)", value)
	}
	return value, nil
}

// releaseAssetName returns the GitHub release asset name for the running binary's
// platform (e.g. board-darwin-arm64). We use runtime.GOOS/GOARCH, not "go env",
// because we overwrite the current executable—so we must fetch the same OS/arch
// as the binary that is running, or the next run will be the wrong format.
func releaseAssetName() string {
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	return fmt.Sprintf("board-%s-%s%s", runtime.GOOS, runtime.GOARCH, suffix)
}

const checksumsAssetName = "checksums.txt"

type downloadOptions struct {
	verify         bool
	currentVersion string
	force          bool
	// exePath overrides the executable to replace (tests).
	exePath string
}

type downloadResult struct {
	version  string
	upToDate bool
}

// downloadReleaseAsset fetches the asset from the repo's latest release,
// verifies it against the release's checksums.txt, and replaces the running
// executable. The release tag is read from the redirect URL.
func downloadReleaseAsset(baseURL, repo, asset string, opts downloadOptions) (downloadResult, error) {
	// GitHub redirects latest/download -> releases/download/<tag>/<asset> ->
	// a CDN URL without the tag, so record the tag from the redirect chain.
	version := ""
	client := http.Client{
		Timeout: 60 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if v := parseReleaseTagFromURL(req.URL); v != "" && version == "" {
				version = v
			}
			return nil
		},
	}
	downloadURL := fmt.Sprintf("%s/%s/releases/latest/download/%s", baseURL, repo, asset)
	resp, err := client.Get(downloadURL)
	if err != nil {
		return downloadResult{}, fmt.Errorf("failed to download release asset: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return downloadResult{}, fmt.Errorf("release asset request returned %d (%s)", resp.StatusCode, downloadURL)
	}
	if version == "" {
		version = parseReleaseTagFromURL(resp.Request.URL)
	}
	if !opts.force && version != "" && opts.currentVersion != "" && opts.currentVersion != "dev" &&
		strings.TrimPrefix(version, "v") == strings.TrimPrefix(opts.currentVersion, "v") {
		return downloadResult{version: version, upToDate: true}, nil
	}

	exe := opts.exePath
	if exe == "" {
		if exe, err = os.Executable(); err != nil {
			return downloadResult{}, err
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
	}

	// Stage the download next to the executable so the final rename never
	// crosses filesystems (EXDEV from /tmp to /usr/local/bin on Linux).
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".board-update-*")
	if err != nil {
		return downloadResult{}, fmt.Errorf("cannot write next to %s: %w", exe, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, hasher), resp.Body); err != nil {
		tmp.Close()
		return downloadResult{}, err
	}
	if err := tmp.Close(); err != nil {
		return downloadResult{}, err
	}

	if opts.verify {
		sumsURL := fmt.Sprintf("%s/%s/releases/latest/download/%s", baseURL, repo, checksumsAssetName)
		if version != "" {
			sumsURL = fmt.Sprintf("%s/%s/releases/download/%s/%s", baseURL, repo, version, checksumsAssetName)
		}
		want, err := fetchChecksum(&client, sumsURL, asset)
		if err != nil {
			return downloadResult{}, fmt.Errorf("cannot verify download: %w (use --no-verify to skip, unsafe)", err)
		}
		got := hex.EncodeToString(hasher.Sum(nil))
		if !strings.EqualFold(got, want) {
			return downloadResult{}, fmt.Errorf("checksum mismatch for %s: got %s, want %s", asset, got, want)
		}
	}

	if err := os.Chmod(tmpName, 0o755); err != nil {
		return downloadResult{}, err
	}
	if err := replaceExecutable(tmpName, exe); err != nil {
		return downloadResult{}, err
	}
	return downloadResult{version: version}, nil
}

// fetchChecksum downloads a sha256sum-style checksums file and returns the
// hash listed for asset.
func fetchChecksum(client *http.Client, url, asset string) (string, error) {
	resp, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s returned %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == asset {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("%s has no entry for %s", checksumsAssetName, asset)
}

// replaceExecutable moves src over dst. Windows cannot overwrite a running
// executable, so the old one is moved aside first.
func replaceExecutable(src, dst string) error {
	if runtime.GOOS == "windows" {
		old := dst + ".old"
		_ = os.Remove(old)
		if err := os.Rename(dst, old); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return os.Rename(src, dst)
}

// parseReleaseTagFromURL extracts the release tag from a GitHub release download URL,
// e.g. "https://github.com/owner/repo/releases/download/v0.2.0/board-darwin-arm64" -> "v0.2.0".
func parseReleaseTagFromURL(u *url.URL) string {
	path := strings.TrimPrefix(u.Path, "/")
	// path is like "owner/repo/releases/download/TAG/asset"
	prefix := "releases/download/"
	if idx := strings.Index(path, prefix); idx >= 0 {
		rest := path[idx+len(prefix):]
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			return rest[:slash]
		}
	}
	return ""
}

func validateRepoPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(abs, "go.mod")); err != nil {
		return "", fmt.Errorf("%s is not a board repo (missing go.mod)", abs)
	}
	if _, err := os.Stat(filepath.Join(abs, "cmd", "board", "main.go")); err != nil {
		return "", fmt.Errorf("%s is not a board repo (missing cmd/board/main.go)", abs)
	}
	return abs, nil
}
