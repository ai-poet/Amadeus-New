//go:build linux && !android

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type desktopLibSpec struct {
	name       string
	candidates []string
	// symbols are a few functions the library must export: a library that
	// loads but lacks them (an older release) breaks nsgo just the same, so
	// the dynamic symbol table is read to look for them.
	symbols []string
}

var requiredDesktopLibs = []desktopLibSpec{
	{
		name:       "GTK 4",
		candidates: []string{"libgtk-4.so.1", "libgtk-4.so.0", "libgtk-4.so"},
		symbols:    []string{"gtk_init_check", "gtk_window_new"},
	},
	{
		name:       "GIO",
		candidates: []string{"libgio-2.0.so.0", "libgio-2.0.so"},
		symbols:    []string{"g_main_context_iteration"},
	},
	{
		name:       "WebKitGTK 6.0",
		candidates: []string{"libwebkitgtk-6.0.so.4", "libwebkitgtk-6.0.so.0", "libwebkitgtk-6.0.so"},
		symbols:    []string{"webkit_web_view_new"},
	},
}

// libPresent probes whether any candidate shared library filename is available
// on the host. Overridden in unit tests.
var libPresent = defaultLibPresent

// desktopLibsCheck verifies that the shared libraries required by the Linux
// NSGo GTK4 + WebKitGTK 6.0 backend are installed before invoking nsgo.Run.
func desktopLibsCheck() error {
	var missing []string
	for _, spec := range requiredDesktopLibs {
		if !libPresent(spec.candidates...) {
			missing = append(missing, fmt.Sprintf("%s (%s)", spec.name, spec.candidates[0]))
			continue
		}
		if !elfSymbolsPresent(spec.candidates, spec.symbols) {
			missing = append(missing, fmt.Sprintf("%s (%s: 版本过旧，缺少 %s)", spec.name, spec.candidates[0], strings.Join(spec.symbols, ", ")))
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf(
		"缺少桌面运行库（缺: %s）；请安装 libgtk-4-1 与 libwebkitgtk-6.0-4（Debian/Ubuntu: sudo apt install libgtk-4-1 libwebkitgtk-6.0-4）",
		strings.Join(missing, ", "),
	)
}

var defaultLibDirs = []string{
	"/usr/lib",
	"/usr/local/lib",
	"/lib",
	"/usr/lib64",
	"/lib64",
	"/usr/lib/x86_64-linux-gnu",
	"/lib/x86_64-linux-gnu",
	"/usr/lib/aarch64-linux-gnu",
	"/lib/aarch64-linux-gnu",
}

func defaultLibPresent(candidates ...string) bool {
	if len(candidates) == 0 {
		return true
	}

	// 1. Check LD_LIBRARY_PATH first to match dynamic linker precedence.
	if envDirs := os.Getenv("LD_LIBRARY_PATH"); envDirs != "" {
		for _, dir := range filepath.SplitList(envDirs) {
			if dir == "" {
				continue
			}
			for _, name := range candidates {
				if regularOrSymlinkExists(filepath.Join(dir, name)) {
					return true
				}
			}
		}
	}

	// 2. Query ldconfig cache when available.
	if cached := loadLdconfigCache(); len(cached) > 0 {
		for _, name := range candidates {
			if paths, ok := cached[name]; ok {
				for _, p := range paths {
					if p == "" || regularOrSymlinkExists(p) {
						return true
					}
				}
			}
		}
	}

	// 3. Fallback scan of common library directories.
	for _, dir := range defaultLibDirs {
		for _, name := range candidates {
			if regularOrSymlinkExists(filepath.Join(dir, name)) {
				return true
			}
		}
	}
	return false
}

func regularOrSymlinkExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func findLdconfig() string {
	if p, err := exec.LookPath("ldconfig"); err == nil {
		return p
	}
	for _, p := range []string{"/sbin/ldconfig", "/usr/sbin/ldconfig"} {
		if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Mode()&0111 != 0 {
			return p
		}
	}
	return ""
}

func loadLdconfigCache() map[string][]string {
	ldconfig := findLdconfig()
	if ldconfig == "" {
		return nil
	}
	out, err := exec.Command(ldconfig, "-p").Output()
	if err != nil {
		return nil
	}
	return parseLdconfigOutput(string(out))
}

func parseLdconfigOutput(out string) map[string][]string {
	libs := make(map[string][]string)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		// Entries have the form: "<soname> (flags) => <path>"
		soname := fields[0]
		if !strings.Contains(soname, ".so") {
			continue
		}
		target := ""
		for i := 1; i < len(fields)-1; i++ {
			if fields[i] == "=>" {
				target = fields[i+1]
				break
			}
		}
		libs[soname] = append(libs[soname], target)
	}
	return libs
}

// elfSymbolsPresent reports whether the first candidate library that carries
// the symbols exports each of them. It reads the files without loading them:
// the first field of an ELF64 symbol table entry is st_name, an offset into
// .dynstr, and constructors that bound from other libraries (a layer-shell
// shim) break ld.so on such a host, so the probe never dlopens GTK here.
// Without Python 3 to read the ELF, it assumes the libraries are complete:
// the check is a startup hint, not a gate.
func elfSymbolsPresent(candidates, symbols []string) bool {
	if len(symbols) == 0 {
		return true
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		return true
	}
	return elfExports(python, findLib(candidates), symbols)
}

// findLib returns the path of the first candidate that exists.
func findLib(candidates []string) string {
	if envDirs := os.Getenv("LD_LIBRARY_PATH"); envDirs != "" {
		for _, dir := range filepath.SplitList(envDirs) {
			if dir == "" {
				continue
			}
			for _, name := range candidates {
				if p := filepath.Join(dir, name); regularOrSymlinkExists(p) {
					return p
				}
			}
		}
	}
	if cached := loadLdconfigCache(); len(cached) > 0 {
		for _, name := range candidates {
			for _, p := range cached[name] {
				if p != "" && regularOrSymlinkExists(p) {
					return p
				}
			}
		}
	}
	for _, dir := range defaultLibDirs {
		for _, name := range candidates {
			if p := filepath.Join(dir, name); regularOrSymlinkExists(p) {
				return p
			}
		}
	}
	return candidates[0]
}

// elfDynSymScript prints the names the ELF64 library at argv[1] defines.
const elfDynSymScript = `import struct, sys
data = open(sys.argv[1], 'rb').read()
if data[:4] != b'\x7fELF' or data[4] != 2:
    sys.exit(0)
shoff, = struct.unpack_from('<Q', data, 0x28)
shentsize, shnum = struct.unpack_from('<HH', data, 0x3a)
if shentsize != 64 or shoff == 0 or shnum == 0:
    sys.exit(0)
sections = [struct.unpack_from('<IIQQQQIIQQ', data, shoff + i * shentsize) for i in range(shnum)]
names = set()
for sh in sections:
    if sh[1] != 11:  # SHT_DYNSYM
        continue
    strtab = sections[sh[6]]
    for off in range(sh[4], sh[4] + sh[5], 24):
        st_name, = struct.unpack_from('<I', data, off)
        end = data.index(b'\0', strtab[4] + st_name)
        names.add(data[strtab[4] + st_name:end].decode('utf-8', 'replace'))
sys.stdout.write('\n'.join(sorted(names)))
`

// elfExports runs elfDynSymScript and reports whether the output names every
// wanted symbol. Python errors count as present (see elfSymbolsPresent).
func elfExports(python, lib string, symbols []string) bool {
	cmd := exec.Command(python, "-I", "-c", elfDynSymScript, lib)
	out, err := cmd.Output()
	if err != nil {
		// The script exits 0 without output for a library that is not ELF64.
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return true
		}
		// Python is there but could not run the script: no answer.
		return true
	}
	if len(out) == 0 {
		return true
	}
	have := make(map[string]struct{})
	for line := range strings.SplitSeq(string(out), "\n") {
		have[line] = struct{}{}
	}
	for _, want := range symbols {
		if _, ok := have[want]; !ok {
			return false
		}
	}
	return true
}
