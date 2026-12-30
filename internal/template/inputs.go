package template

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// keyedEnv are the environment variables, besides the EM_ and EMCC_ ones,
// that change what SCons builds: SCONSFLAGS adds to the command line, Godot's
// SConstruct reads BUILD_NAME and GODOT_VERSION_STATUS into the engine's
// version, and the Web platform passes the whole environment to the
// compiler (platform/web/detect.py), whose include path the C_INCLUDE
// variables extend.
var keyedEnv = []string{"SCONSFLAGS", "BUILD_NAME", "GODOT_VERSION_STATUS", "CPATH", "C_INCLUDE_PATH", "CPLUS_INCLUDE_PATH"}

// keyedEnvPrefixes are the prefixes of Emscripten's own variables: EMCC_CFLAGS
// adds compiler flags, and EM_<SETTING> overrides its configuration, such as
// the LLVM it runs.
var keyedEnvPrefixes = []string{"EM_", "EMCC_"}

// KeyedEnv returns the variables of environ that change what SCons builds,
// and so are part of a template's key: those Inputs reads.
func KeyedEnv(environ []string) []string {
	var out []string
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if keyed(name) {
			out = append(out, kv)
		}
	}
	return out
}

func keyed(name string) bool {
	return slices.Contains(keyedEnv, name) || slices.ContainsFunc(keyedEnvPrefixes, func(p string) bool {
		return strings.HasPrefix(name, p)
	})
}

// environ returns the environment the tools run with.
func (t Toolchain) environ() []string {
	if t.Env != nil {
		return t.Env
	}
	return os.Environ()
}

// Inputs returns what, besides the Godot and Emscripten versions, the build
// profile and the flags, decides the template SCons builds in the source
// tree with the toolchain's environment:
//
//   - "source": the tree's git commit, and a hash of its local changes
//     (tracked and untracked, not ignored files), if it is a git checkout;
//   - "custom.py": the hash of the tree's custom.py, which SConstruct reads
//     for options (git ignores it);
//   - "env:NAME": the environment variables that change the build;
//   - "profile:PATH" and "custom_modules:PATH": the hash of the option file
//     and of the module folders that SCONSFLAGS names.
//
// Module folders named only inside custom.py are covered by custom.py's
// hash, not by their contents.
func (t Toolchain) Inputs(ctx context.Context) (map[string]string, error) {
	in := map[string]string{}
	if source, err := gitState(ctx, t.GodotSrc); err != nil {
		return nil, err
	} else if source != "" {
		in["source"] = source
	}
	if sum, err := fileHash(filepath.Join(t.GodotSrc, "custom.py")); err == nil {
		in["custom.py"] = sum
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, kv := range t.environ() {
		name, value, _ := strings.Cut(kv, "=")
		if keyed(name) {
			in["env:"+name] = value
		}
	}
	// SCons splits SCONSFLAGS as a shell would; options with spaces in
	// their paths are rare enough to read as Fields.
	for arg := range strings.FieldsSeq(in["env:SCONSFLAGS"]) {
		name, value, ok := strings.Cut(arg, "=")
		if !ok {
			continue
		}
		switch name {
		case "profile":
			// SConstruct reads the file, or the file with .py added.
			for _, p := range []string{value, value + ".py"} {
				if sum, err := fileHash(t.inTree(p)); err == nil {
					in["profile:"+p] = sum
					break
				}
			}
		case "custom_modules":
			for p := range strings.SplitSeq(value, ",") {
				if p = strings.TrimSpace(p); p == "" {
					continue
				}
				sum, err := treeHash(t.inTree(p))
				if err != nil {
					return nil, fmt.Errorf("SCONSFLAGS custom_modules: %w", err)
				}
				in["custom_modules:"+p] = sum
			}
		}
	}
	return in, nil
}

// inTree resolves a path SCons reads relative to the source tree.
func (t Toolchain) inTree(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(t.GodotSrc, p)
}

// gitState returns the source tree's commit, with "+" and a hash of its
// local changes if it has any, or "" if it is not a git checkout.
func gitState(ctx context.Context, src string) (string, error) {
	git := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", src}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
		return cmd.Output()
	}
	if _, err := os.Stat(filepath.Join(src, ".git")); err != nil {
		return "", nil
	}
	head, err := git("rev-parse", "HEAD")
	if err != nil {
		// A tree with .git but no git to read it: the version is all
		// there is to go on.
		if errors.Is(err, exec.ErrNotFound) {
			return "", nil
		}
		return "", fmt.Errorf("reading the git state of %s: %w", src, err)
	}
	commit := strings.TrimSpace(string(head))
	// The lock is gdslim's own file, not a change to the source.
	exclude := ":(exclude)" + LockName
	status, err := git("status", "--porcelain=v1", "-z", "--untracked-files=all", "--", ".", exclude)
	if err != nil {
		return "", fmt.Errorf("reading the git state of %s: %w", src, err)
	}
	if len(status) == 0 {
		return commit, nil
	}
	h := sha256.New()
	diff, err := git("diff", "--binary", "--no-ext-diff", "--no-textconv", "HEAD", "--", ".", exclude)
	if err != nil {
		return "", fmt.Errorf("reading the local changes in %s: %w", src, err)
	}
	h.Write(diff)
	untracked, err := git("ls-files", "-z", "--others", "--exclude-standard", "--", ".", exclude)
	if err != nil {
		return "", fmt.Errorf("reading the local changes in %s: %w", src, err)
	}
	for name := range bytes.SplitSeq(untracked, []byte{0}) {
		if len(name) == 0 {
			continue
		}
		sum, err := untrackedHash(filepath.Join(src, string(name)))
		if err != nil {
			return "", err
		}
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00", name, sum)
	}
	return commit + "+" + hex.EncodeToString(h.Sum(nil)), nil
}

// untrackedHash hashes an untracked entry without following symbolic links,
// so broken links and directory links do not fail the scan and retargeting a
// link changes the hash even when the target contents match.
func untrackedHash(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		sum := sha256.Sum256([]byte("symlink\x00" + target))
		return hex.EncodeToString(sum[:]), nil
	}
	return fileHash(path)
}

func fileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// treeHash hashes every file's path and contents (and every symbolic link's
// path and target, without following it) under dir, skipping .git.
func treeHash(dir string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.Type().IsRegular() && d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		sum, err := untrackedHash(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00", filepath.ToSlash(rel), sum)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil)), err
}
