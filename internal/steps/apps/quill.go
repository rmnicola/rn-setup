package apps

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rmnicola/rn-setup/internal/engine"
)

// Quill (Telegram) ships as a bundle tarball with its own install.sh instead
// of an Arch package. Upstream takes the release tag and its checksums from
// its signed website (only main can deploy it), not from GitHub's "latest";
// the install.sh then copies the bundle to ~/.local/opt/quill and links
// ~/.local/bin/quill. Versions are never pinned: always the latest release.
const (
	quillLabel   = "quill"
	quillRepo    = "shinycake/quill"
	quillAsset   = "quill-linux-x86_64-bundle.tar.gz"
	quillPkgDir  = "quill-linux-x86_64"
	quillSiteDef = "https://shinycake.github.io/quill/data"
)

var quillTagPattern = regexp.MustCompile(`^v[0-9]+(\.[0-9]+)+$`)

func (c Config) quillSiteURL() string {
	if c.QuillSiteURL != "" {
		return strings.TrimSuffix(c.QuillSiteURL, "/")
	}
	return quillSiteDef
}

type quillState struct {
	tag       string
	expected  string
	lookupErr error
	installed bool
	pending   bool
}

func (s *Step) inspectQuill(ctx context.Context, env *engine.Env) (quillState, error) {
	st := quillState{installed: isExecutable(binPath(env, quillLabel))}
	marker, err := readTrimmed(markerPath(env, quillLabel))
	if err != nil {
		return st, fmt.Errorf("read %s version marker: %w", quillLabel, err)
	}
	st.tag, st.expected, st.lookupErr = s.latestQuill(ctx)
	st.pending = st.lookupErr != nil || !st.installed || marker != st.tag
	return st, nil
}

// latestQuill resolves the current release tag and the bundle checksum from
// Quill's website. A missing checksum entry is an error, never a pass.
func (s *Step) latestQuill(ctx context.Context) (tag, expected string, err error) {
	site := s.cfg.quillSiteURL()
	data, err := s.cfg.fetchMetadata(ctx, site+"/release-tag.txt")
	if err != nil {
		return "", "", fmt.Errorf("look up latest quill release: %w", err)
	}
	tag = strings.TrimSpace(string(data))
	if !quillTagPattern.MatchString(tag) {
		return "", "", fmt.Errorf("look up latest quill release: unexpected tag %q", tag)
	}
	data, err = s.cfg.fetchMetadata(ctx, site+"/sums/"+tag+".txt")
	if err != nil {
		return "", "", fmt.Errorf("download quill checksums: %w", err)
	}
	expected, ok := findChecksum(string(data), quillAsset)
	if !ok {
		return "", "", fmt.Errorf("quill checksums of %s have no entry for %s", tag, quillAsset)
	}
	return tag, expected, nil
}

func (s *Step) applyQuill(ctx context.Context, env *engine.Env, warn func(string, ...any)) ([]engine.Action, error) {
	st, err := s.inspectQuill(ctx, env)
	if err != nil {
		return nil, err
	}
	if st.lookupErr != nil {
		// Same rule as rn-pad: an unreachable release lookup warns for
		// this app only instead of aborting the remaining applications.
		warn("could not determine the latest %s release: %v", quillLabel, st.lookupErr)
		return nil, nil
	}
	if !st.pending {
		return nil, nil
	}
	// The package's files are loaded lazily, so quit a running copy before
	// replacing it (as upstream's installer does).
	if st.installed {
		if err := run(ctx, env, binPath(env, quillLabel), "--quit"); err != nil {
			warn("could not quit running %s before updating: %v", quillLabel, err)
		}
	}
	cache := cacheDir(env, quillLabel)
	if err := cleanCache(cache); err != nil {
		return nil, err
	}
	env.Log("downloading %s %s (%s)", quillLabel, st.tag, quillAsset)
	file := filepath.Join(cache, quillAsset)
	sum, err := s.cfg.download(ctx, s.cfg.assetURL(quillRepo, st.tag, quillAsset), file)
	if err != nil {
		return nil, err
	}
	if err := compareChecksum(quillAsset, sum, st.expected); err != nil {
		_ = os.Remove(file)
		return nil, err
	}
	stage, err := os.MkdirTemp(cache, "stage-*")
	if err != nil {
		return nil, fmt.Errorf("create staging directory: %w", err)
	}
	defer os.RemoveAll(stage)
	if err := run(ctx, env, "tar", "-xzf", file, "-C", stage); err != nil {
		return nil, err
	}
	pkg := filepath.Join(stage, quillPkgDir)
	if err := checkInStage(stage, filepath.Join(pkg, quillLabel)); err != nil {
		return nil, err
	}
	installSh := filepath.Join(pkg, "install.sh")
	if err := checkInStage(stage, installSh); err != nil {
		return nil, err
	}
	if err := run(ctx, env, "bash", installSh, filepath.Join(env.Home, ".local")); err != nil {
		return nil, err
	}
	if !isExecutable(binPath(env, quillLabel)) {
		return nil, fmt.Errorf("quill install.sh did not install %s", binPath(env, quillLabel))
	}
	// install.sh copies the pristine icons over the themed ones; re-apply
	// the Omarchy theme recolor when the helper is present.
	if err := run(ctx, env, "omarchy-themed-icons"); err != nil {
		warn("could not recolor icons with omarchy-themed-icons: %v", err)
	}
	if err := atomicWrite(markerPath(env, quillLabel), strings.NewReader(st.tag+"\n"), 0o644); err != nil {
		return nil, fmt.Errorf("write version marker: %w", err)
	}
	return []engine.Action{releaseAction(binPath(env, quillLabel), quillLabel, st.tag, true, nil)}, nil
}

// checkInStage requires path to be a regular file inside the staging
// directory, following links: a package must not make the installer run or
// link a host file from outside the bundle.
func checkInStage(stage, path string) error {
	root, err := filepath.EvalSymlinks(stage)
	if err != nil {
		return fmt.Errorf("resolve staging directory: %w", err)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", filepath.Base(path), err)
	}
	if !strings.HasPrefix(real, root+string(filepath.Separator)) {
		return fmt.Errorf("%s links outside the package: %s", filepath.Base(path), real)
	}
	info, err := os.Stat(real)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("package %s is not a regular file", filepath.Base(path))
	}
	return nil
}
