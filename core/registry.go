package core

// The plugin registry's source (docs/adr/0016-signed-plugin-registry.md):
// a registry.json signed with ed25519, fetched over
// https, kept in the data directory and verified again on every read.

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/plugins"
	"github.com/godwit-email/godwit/core/store"
)

// RegistrySource is where the registry comes from and the key it is signed with.
type RegistrySource struct {
	URL       string // registry.json; its signature is URL + ".sig"
	PublicKey ed25519.PublicKey
	Client    *http.Client // nil: one through the user's proxy with registryTimeout
}

const (
	registryURL = "https://dl.godwit.email/plugins/registry.json"
	// registryPublicKey verifies registry.json (base64 ed25519). Its private key
	// is the plugins repository's secret GODWIT_REGISTRY_KEY; rotating it
	// needs a Godwit release (docs/registry/README.md).
	registryPublicKey = "bm291vHdLh6gATDFvUsm3tQ1aWd0qGZOjxfsnC79drs="

	maxRegistry     = 4 << 20
	maxRegistrySig  = 1 << 10
	registryTimeout = 5 * time.Minute
	registryEvery   = 24 * time.Hour
)

// registryFirst is how long after start the first background refresh waits.
var registryFirst = time.Minute

// Tests: registryDownloaded runs after an install's download, before it
// commits; registryStageFails fails a refresh's cache write.
var (
	registryDownloaded func()
	registryStageFails bool
)

// DefaultRegistry is Godwit's own registry, nil while it has no key.
var DefaultRegistry = func() *RegistrySource {
	key, err := base64.StdEncoding.DecodeString(registryPublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil
	}
	return &RegistrySource{URL: registryURL, PublicKey: key}
}()

var (
	ErrRegistryOff       = errors.New("no plugin registry is configured")
	ErrRegistrySignature = errors.New("the plugin registry's signature does not match")
	ErrRegistryStale     = errors.New("the plugin registry is older than the one Godwit has")
	ErrRegistryMismatch  = errors.New("the downloaded file does not match the plugin registry; it was discarded")

	errRegistryTooLarge = errors.New("larger than the plugin registry allows")
)

// RegistryView is what the extensions page shows of the registry. Stale is
// why the last refresh failed ("" once one succeeds); the entries are then
// the cached registry's.
type RegistryView struct {
	On      bool
	Updated time.Time
	Stale   string
	Entries []RegistryEntry
}

// RegistryEntry is one registry plugin for this build: Version is the
// release it would install ("" none, Unavailable says why: "platform", "abi"
// or "godwit:<min>"); Installed and InstalledTrust describe what is installed
// under its name; Update is a newer listed release for a listed install.
// Native and Script are its kind, neither when this build reads no release.
// Category, Publisher and DataFlow are the reviewers' (ADR 0032), "" in a
// registry from before them; Permissions, Capabilities and Configurable are the
// release's manifest.
type RegistryEntry struct {
	Name                                            string
	Title, Summary                                  plugins.Text
	Category, Publisher, DataFlow                   string
	Homepage                                        string
	Permissions                                     plugins.Permissions
	Capabilities                                    []string
	Configurable                                    bool
	Native, Script                                  bool
	Version, Unavailable, Installed, InstalledTrust string
	Update                                          bool
}

// registryCache is the cached registry with its signature, in one file so a
// failed write never pairs a registry with another one's signature.
func (s *Service) registryCache() string { return filepath.Join(s.dataDir, "plugin-registry.cache") }

type cachedRegistryFile struct{ Body, Sig []byte }

// RefreshPluginRegistry fetches the registry, verifies it and, if it is not
// older than the cached one, caches it and applies it to the installed
// plugins: files it no longer lists stop (trust_revoked), and files the
// user allowed that it lists become listed. On any failure the cache and
// the plugins stay as they were. It fetches whatever Settings.PluginRegistry
// says: that switch stops only the refreshes nobody asked for.
func (s *Service) RefreshPluginRegistry(ctx context.Context) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	src := s.opts.Registry
	if src == nil {
		return ErrRegistryOff
	}
	err = s.refreshRegistry(ctx, src)
	if err == nil {
		s.sweepAssets(ctx) // a revoked release's model files go; after refreshRegistry released its locks
	}
	s.registryMu.Lock()
	s.registryErr = ""
	if err != nil {
		s.registryErr = err.Error()
	}
	s.registryMu.Unlock()
	return err
}

func (s *Service) refreshRegistry(ctx context.Context, src *RegistrySource) error {
	body, err := fetchRegistryFile(ctx, s.registryClient(src), src.URL, maxRegistry, nil)
	if err != nil {
		return err
	}
	sig, err := fetchRegistryFile(ctx, s.registryClient(src), src.URL+".sig", maxRegistrySig, nil)
	if err != nil {
		return err
	}
	reg, err := verifyRegistry(src.PublicKey, body, sig)
	if err != nil {
		return err
	}
	s.registryMu.Lock() // one refresh writes the cache at a time
	defer s.registryMu.Unlock()
	// An older registry, or another one with the same timestamp, is a stale copy or a replay.
	if old, oldBody, err := s.readRegistryCache(src); err == nil &&
		(reg.Updated.Before(old.Updated) || reg.Updated.Equal(old.Updated) && !bytes.Equal(body, oldBody)) {
		return ErrRegistryStale
	}
	// The cache is committed first and applied after; a refresh cut short
	// between the two is finished at the next start (applyCachedRegistry).
	if registryStageFails {
		return errors.New("plugin registry: cannot write its cache (test)")
	}
	b, _ := json.Marshal(cachedRegistryFile{Body: body, Sig: sig})
	if err := store.WriteFileAtomic(s.registryCache(), b); err != nil {
		return err
	}
	return s.applyRegistry(ctx, reg)
}

// applyCachedRegistry applies the cached registry again, so a revocation
// committed by a refresh that did not finish holds before any plugin starts.
func (s *Service) applyCachedRegistry(ctx context.Context) error {
	s.registryMu.Lock()
	defer s.registryMu.Unlock()
	reg, err := s.cachedRegistry(s.opts.Registry)
	if err != nil {
		return nil // none yet, or not valid: nothing to apply
	}
	return s.applyRegistry(ctx, reg)
}

// registryClient is src's client, else one through the user's proxy, as
// mail and the model catalog go.
func (s *Service) registryClient(src *RegistrySource) *http.Client {
	if src.Client != nil {
		return src.Client
	}
	return &http.Client{Transport: conn.HTTPTransport(), Timeout: registryTimeout}
}

func fetchRegistryFile(ctx context.Context, c *http.Client, url string, limit int64, progress func(int64)) ([]byte, error) {
	if !strings.HasPrefix(url, "https://") {
		return nil, fmt.Errorf("plugin registry: %s is not https", url)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("plugin registry: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("plugin registry: %s answered %s", url, resp.Status)
	}
	var reader io.Reader = io.LimitReader(resp.Body, limit+1)
	if progress != nil {
		reader = &registryProgressReader{Reader: reader, progress: progress}
	}
	b, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("plugin registry: %w", err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("plugin registry: %s: %w (%d bytes)", url, errRegistryTooLarge, limit)
	}
	return b, nil
}

type registryProgressReader struct {
	io.Reader
	done     int64
	progress func(int64)
}

func (r *registryProgressReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.done += int64(n)
	if n > 0 {
		r.progress(r.done)
	}
	return n, err
}

func verifyRegistry(pub ed25519.PublicKey, body, sig []byte) (plugins.Registry, error) {
	raw, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(sig)))
	if err != nil || !ed25519.Verify(pub, body, raw) {
		return plugins.Registry{}, ErrRegistrySignature
	}
	return plugins.ParseRegistry(body)
}

// cachedRegistry reads and verifies the cached registry; fs.ErrNotExist when there is none.
func (s *Service) cachedRegistry(src *RegistrySource) (plugins.Registry, error) {
	reg, _, err := s.readRegistryCache(src)
	return reg, err
}

// readRegistryCache is the cached registry and its signed body.
func (s *Service) readRegistryCache(src *RegistrySource) (plugins.Registry, []byte, error) {
	b, err := os.ReadFile(s.registryCache())
	if err != nil {
		return plugins.Registry{}, nil, err
	}
	var c cachedRegistryFile
	if err := json.Unmarshal(b, &c); err != nil {
		return plugins.Registry{}, nil, ErrRegistrySignature
	}
	reg, err := verifyRegistry(src.PublicKey, c.Body, c.Sig)
	return reg, c.Body, err
}

// ListPluginRegistry is the cached registry as this build sees it.
func (s *Service) ListPluginRegistry(ctx context.Context) (RegistryView, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return RegistryView{}, err
	}
	defer end()
	src := s.opts.Registry
	if src == nil {
		return RegistryView{}, nil
	}
	s.registryMu.Lock()
	v := RegistryView{On: true, Stale: s.registryErr, Entries: []RegistryEntry{}}
	reg, err := s.cachedRegistry(src)
	s.registryMu.Unlock()
	if errors.Is(err, fs.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return RegistryView{}, err
	}
	s.pluginsMu.RLock()
	rows, err := s.pluginRows(ctx, "")
	s.pluginsMu.RUnlock()
	if err != nil {
		return RegistryView{}, err
	}
	v.Updated = reg.Updated
	for _, p := range reg.Plugins {
		e := RegistryEntry{Name: p.Name, Title: p.Title, Summary: p.Summary, Category: p.Category, Publisher: p.Publisher, DataFlow: p.DataFlow, Homepage: p.Homepage}
		rel, _, why := p.Pick(plugins.PlatformKey(), s.opts.AppVersion)
		e.Version, e.Unavailable = rel.Version, why
		if why != "" && len(p.Releases) > 0 {
			rel = p.Releases[0]
		}
		if why == "" || len(p.Releases) > 0 {
			e.Native, e.Script = rel.Parsed.IsNative(), !rel.Parsed.IsNative()
			e.Permissions, e.Capabilities, e.Configurable = rel.Parsed.Permissions, rel.Parsed.Capabilities, len(rel.Parsed.Config) > 0
		}
		if r, ok := rows[p.Name]; ok {
			e.Installed, e.InstalledTrust = r.m.Version, r.trust
			e.Update = r.trust == "listed" && e.Version != "" && plugins.CompareVersions(e.Version, r.m.Version) > 0
		}
		v.Entries = append(v.Entries, e)
	}
	return v, nil
}

// applyRegistry revokes listed packages reg no longer lists and promotes
// user-allowed packages it lists exactly (ADR 0016).
func (s *Service) applyRegistry(ctx context.Context, reg plugins.Registry) error {
	s.pluginsMu.Lock()
	defer s.pluginsMu.Unlock()
	rows, err := s.pluginRows(ctx, "")
	if err != nil {
		return err
	}
	byName := map[string]plugins.RegistryPlugin{}
	for _, p := range reg.Plugins {
		byName[p.Name] = p
	}
	changed := false
	for name, r := range rows {
		key := plugins.PlatformKey()
		if !r.m.IsNative() {
			key = plugins.AnyPlatform
		}
		// The registry lists the installed package itself: its version, its file, its manifest and its assets.
		reviewed := r.libraryHash != "" && slices.ContainsFunc(byName[name].Releases, func(rel plugins.RegistryRelease) bool {
			a, ok := rel.Artifacts[key]
			return ok && a.SHA256 == r.libraryHash && rel.Version == r.m.Version &&
				plugins.AssetsDigest(rel.AssetsFor(plugins.PlatformKey())) == r.assetsDigest
		}) && s.isReviewedPackage(name, r, byName[name])
		switch {
		case r.trust == "listed" && !reviewed:
			if _, err := s.db.Execute(ctx, "UPDATE plugins SET enabled = 0, disabled_reason = ?, granted_hash = '', trust = '' WHERE name = ?", disabledRevoked, name); err != nil {
				return err
			}
			s.stopPlugin(name)
			changed = true
		case r.trust == "user" && reviewed:
			if _, err := s.db.Execute(ctx, "UPDATE plugins SET trust = 'listed' WHERE name = ?", name); err != nil {
				return err
			}
			changed = true
		}
	}
	if changed {
		s.bus.Publish(events.Event{Type: events.PluginsChanged})
	}
	return nil
}

// isReviewedPackage reports whether the installed files of r are exactly a
// release of p at r's version: its manifest and its one file, nothing else.
func (s *Service) isReviewedPackage(name string, r pluginRow, p plugins.RegistryPlugin) bool {
	i := slices.IndexFunc(p.Releases, func(rel plugins.RegistryRelease) bool { return rel.Version == r.m.Version })
	if i < 0 {
		return false
	}
	installed, _ := json.Marshal(r.m)
	reviewed, _ := json.Marshal(p.Releases[i].Parsed)
	if !bytes.Equal(installed, reviewed) {
		return false
	}
	file := plugins.LibraryName()
	if !r.m.IsNative() {
		file = r.m.Main
	}
	ents, err := os.ReadDir(s.versionDir(name, r.installDir))
	if err != nil {
		return false
	}
	var names []string
	for _, e := range ents {
		if e.Name() != plugins.BuildDir {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	want := []string{"plugin.json", file}
	slices.Sort(want)
	return slices.Equal(names, want)
}

// startRegistryRefresh refreshes the registry registryFirst after start and
// then every registryEvery, until Close; not while Settings.PluginRegistry is
// off, which netSwitched catches up on. Failures show as RegistryView.Stale.
func (s *Service) startRegistryRefresh() {
	ctx, end, err := s.begin(context.Background(), 0)
	if err != nil {
		return
	}
	go func() {
		defer end()
		t := time.NewTimer(registryFirst)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if s.netOn().registry {
				s.RefreshPluginRegistry(ctx)
			}
			t.Reset(registryEvery)
		}
	}()
}

// InstallPluginFromRegistry installs or updates plugin name from the cached
// registry: the newest release this build can take, its file downloaded and
// checked against the registry's size and SHA-256 (a mismatch is
// ErrRegistryMismatch and nothing is installed), then installed as listed.
func (s *Service) InstallPluginFromRegistry(ctx context.Context, name string) (PluginInfo, error) {
	return s.InstallPluginFromRegistryWithProgress(ctx, name, nil)
}

// PluginInstallProgress reports download bytes, then the verify and install stages.
// Done and Total are set only for download; completing it does not complete installation.
type PluginInstallProgress struct {
	Stage       string // "download", "verify", or "install"
	Done, Total int64
}

// PluginInstallEvent is one update of InstallPluginFromRegistryStream: a
// progress step, the installed PluginInfo on completion (Plugin != nil), or a
// mid-stream failure (Err != nil).
type PluginInstallEvent struct {
	Progress PluginInstallProgress
	Plugin   *PluginInfo `json:",omitempty"`
	Err      error       `json:"-"`
}

// StreamError returns the mid-stream failure, if any.
func (e PluginInstallEvent) StreamError() error { return e.Err }

func (s *Service) pickRegistryInstall(name string) (*RegistrySource, plugins.RegistryRelease, plugins.Artifact, error) {
	src := s.opts.Registry
	if src == nil {
		return nil, plugins.RegistryRelease{}, plugins.Artifact{}, ErrRegistryOff
	}
	s.registryMu.Lock()
	reg, err := s.cachedRegistry(src)
	s.registryMu.Unlock()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, plugins.RegistryRelease{}, plugins.Artifact{}, errors.New("the plugin registry has not been read yet")
	}
	if err != nil {
		return nil, plugins.RegistryRelease{}, plugins.Artifact{}, err
	}
	i := slices.IndexFunc(reg.Plugins, func(p plugins.RegistryPlugin) bool { return p.Name == name })
	if i < 0 {
		return nil, plugins.RegistryRelease{}, plugins.Artifact{}, fmt.Errorf("plugin %s is not in the plugin registry", name)
	}
	rel, art, why := reg.Plugins[i].Pick(plugins.PlatformKey(), s.opts.AppVersion)
	if why != "" {
		return nil, plugins.RegistryRelease{}, plugins.Artifact{}, fmt.Errorf("plugin %s cannot be installed here (%s)", name, why)
	}
	return src, rel, art, nil
}

func (s *Service) runRegistryInstall(ctx context.Context, name string, src *RegistrySource, rel plugins.RegistryRelease, art plugins.Artifact, progress func(PluginInstallProgress)) (PluginInfo, error) {
	defer s.sweepAssets(ctx) // an upgrade may leave the old release's model files unused; after the locks below are released
	if err := os.MkdirAll(s.pluginsDir(), 0o700); err != nil {
		return PluginInfo{}, err
	}
	dir, err := os.MkdirTemp(s.pluginsDir(), ".download-") // removed at start if this dies
	if err != nil {
		return PluginInfo{}, err
	}
	defer os.RemoveAll(dir)
	file := plugins.LibraryName()
	if !rel.Parsed.IsNative() {
		file = rel.Parsed.Main
	}
	if err := downloadArtifact(ctx, s.registryClient(src), art, filepath.Join(dir, file), progress); err != nil {
		return PluginInfo{}, fmt.Errorf("plugin %s %s: %w", name, rel.Version, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), rel.Manifest, 0o600); err != nil {
		return PluginInfo{}, err
	}
	if registryDownloaded != nil {
		registryDownloaded()
	}
	// The download ran unlocked; the release may have been revoked since. Check
	// again and install while no refresh can commit in between.
	s.registryMu.Lock()
	defer s.registryMu.Unlock()
	if now, err := s.cachedRegistry(src); err != nil || !listsRelease(now, name, rel, art) {
		return PluginInfo{}, errors.Join(fmt.Errorf("plugin %s %s is no longer in the plugin registry", name, rel.Version), err)
	}
	if progress != nil {
		progress(PluginInstallProgress{Stage: "install"})
	}
	return s.installPlugin(ctx, dir, "listed", plugins.AssetsDigest(rel.AssetsFor(plugins.PlatformKey())))
}

// InstallPluginFromRegistryWithProgress is InstallPluginFromRegistry with an optional
// callback invoked synchronously on the calling goroutine, never after return.
func (s *Service) InstallPluginFromRegistryWithProgress(ctx context.Context, name string, progress func(PluginInstallProgress)) (PluginInfo, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return PluginInfo{}, err
	}
	defer end()
	src, rel, art, err := s.pickRegistryInstall(name)
	if err != nil {
		return PluginInfo{}, err
	}
	return s.runRegistryInstall(ctx, name, src, rel, art, progress)
}

// InstallPluginFromRegistryStream installs plugin name from the cached registry,
// streaming download, verify and install progress and ending with the installed
// PluginInfo.
func (s *Service) InstallPluginFromRegistryStream(ctx context.Context, name string) (<-chan PluginInstallEvent, error) {
	rctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return nil, err
	}
	src, rel, art, err := s.pickRegistryInstall(name)
	if err != nil {
		end()
		return nil, err
	}
	ch := make(chan PluginInstallEvent, 16)
	go func() {
		defer close(ch)
		defer end()
		info, err := s.runRegistryInstall(rctx, name, src, rel, art, func(p PluginInstallProgress) {
			sendStream(rctx, ch, PluginInstallEvent{Progress: p})
		})
		if err != nil {
			sendStreamFinal(rctx, ch, PluginInstallEvent{Err: err})
			return
		}
		sendStreamFinal(rctx, ch, PluginInstallEvent{Plugin: &info})
	}()
	return ch, nil
}

// listsRelease reports whether reg still has plugin name's release rel as
// it was picked: its version, its manifest and its file art for this platform.
func listsRelease(reg plugins.Registry, name string, rel plugins.RegistryRelease, art plugins.Artifact) bool {
	key := plugins.PlatformKey()
	if !rel.Parsed.IsNative() {
		key = plugins.AnyPlatform
	}
	for _, p := range reg.Plugins {
		if p.Name != name {
			continue
		}
		for _, r := range p.Releases {
			if r.Version == rel.Version && bytes.Equal(r.Manifest, rel.Manifest) && r.Artifacts[key] == art &&
				plugins.AssetsDigest(r.AssetsFor(plugins.PlatformKey())) == plugins.AssetsDigest(rel.AssetsFor(plugins.PlatformKey())) {
				return true
			}
		}
	}
	return false
}

// downloadArtifact writes a's file to path if it is exactly a.Size bytes with a.SHA256.
func downloadArtifact(ctx context.Context, c *http.Client, a plugins.Artifact, path string, progress func(PluginInstallProgress)) error {
	var downloaded func(int64)
	if progress != nil {
		downloaded = func(done int64) {
			progress(PluginInstallProgress{Stage: "download", Done: min(done, a.Size), Total: a.Size})
		}
		downloaded(0)
	}
	b, err := fetchRegistryFile(ctx, c, a.URL, a.Size, downloaded)
	if err != nil {
		if errors.Is(err, errRegistryTooLarge) {
			return ErrRegistryMismatch
		}
		return err
	}
	if progress != nil {
		progress(PluginInstallProgress{Stage: "verify"})
	}
	sum := sha256.Sum256(b)
	if int64(len(b)) != a.Size || hex.EncodeToString(sum[:]) != a.SHA256 {
		return ErrRegistryMismatch
	}
	return os.WriteFile(path, b, 0o600)
}
