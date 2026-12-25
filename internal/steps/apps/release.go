package apps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	lookupTimeout   = 15 * time.Second
	downloadTimeout = 15 * time.Minute
	maxMetadataSize = 8 << 20
)

func (c Config) client() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

func (c Config) gitHubURL() string {
	if c.GitHubURL != "" {
		return c.GitHubURL
	}
	return "https://github.com"
}

func (c Config) assetURL(repo, tag, name string) string {
	return fmt.Sprintf("%s/%s/releases/download/%s/%s", c.gitHubURL(), repo, tag, name)
}

var tagPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// latestTag resolves the latest release from the redirect of
// /releases/latest, which unlike the API has no low anonymous rate limit.
func (c Config) latestTag(ctx context.Context, repo string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, c.gitHubURL()+"/"+repo+"/releases/latest", nil)
	if err != nil {
		return "", err
	}
	client := *c.client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("look up latest release of %s: %w", repo, err)
	}
	defer res.Body.Close()
	location, err := res.Location()
	if err != nil {
		return "", fmt.Errorf("look up latest release of %s: unexpected response %s", repo, res.Status)
	}
	tag := path.Base(location.Path)
	if path.Base(path.Dir(location.Path)) != "tag" || !tagPattern.MatchString(tag) {
		return "", fmt.Errorf("look up latest release of %s: unexpected redirect to %s", repo, location)
	}
	return tag, nil
}

func (c Config) get(ctx context.Context, rawURL string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	res, err := c.client().Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("GET %s: %s", rawURL, res.Status)
	}
	return res, nil
}

func (c Config) fetchMetadata(ctx context.Context, rawURL string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	res, err := c.get(ctx, rawURL)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxMetadataSize))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", rawURL, err)
	}
	return data, nil
}

func isSHA256(s string) bool {
	decoded, err := hex.DecodeString(s)
	return err == nil && len(decoded) == sha256.Size
}

func findChecksum(content, name string) (string, bool) {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || !isSHA256(fields[0]) {
			continue
		}
		if path.Base(strings.TrimPrefix(fields[1], "*")) == name {
			return strings.ToLower(fields[0]), true
		}
	}
	return "", false
}

func compareChecksum(name, actual, expected string) error {
	if actual != expected {
		return fmt.Errorf("sha256 mismatch for %s: got %s, want %s", name, actual, expected)
	}
	return nil
}

func fileSHA256(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash %s: %w", file, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// download saves rawURL to dest and returns its sha256.
func (c Config) download(ctx context.Context, rawURL, dest string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	res, err := c.get(ctx, rawURL)
	if err != nil {
		return "", fmt.Errorf("download: %w", err)
	}
	defer res.Body.Close()
	h := sha256.New()
	if err := atomicWrite(dest, io.TeeReader(res.Body, h), 0o644); err != nil {
		return "", fmt.Errorf("download %s: %w", rawURL, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// atomicWrite writes r to a temp file next to dest and renames it into place,
// so a running binary is never truncated.
func atomicWrite(dest string, r io.Reader, perm os.FileMode) (err error) {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".rn-setup-tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	_, copyErr := io.Copy(tmp, r)
	if err := errors.Join(copyErr, tmp.Chmod(perm), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dest)
}

func installBinary(source, dest string) error {
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := atomicWrite(dest, f, 0o755); err != nil {
		return fmt.Errorf("install %s: %w", dest, err)
	}
	return nil
}
