package proto

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestRustProtoStructsMatchGo keeps the wire contract in step with
// crates/winpaste-app/src/services/ipc/proto.rs. Every JSON key on the Rust
// struct must exist on the Go struct and vice versa.
func TestRustProtoStructsMatchGo(t *testing.T) {
	rust := parseRustStructs(t, "Item", "AppInfo", "OcrWord", "Sticky", "Msg")
	goFields := parseGoStructs(t, "Item", "AppInfo", "OcrWord", "Sticky", "Msg")

	for _, name := range []string{"Item", "AppInfo", "OcrWord", "Sticky", "Msg"} {
		r, g := rust[name], goFields[name]
		if r == nil {
			t.Fatalf("proto.rs is missing struct %s", name)
		}
		if g == nil {
			t.Fatalf("proto.go is missing struct %s", name)
		}
		for key := range r {
			if !g[key] {
				t.Errorf("%s: proto.rs field %q has no matching json tag in proto.go", name, key)
			}
		}
		for key := range g {
			if !r[key] {
				t.Errorf("%s: proto.go field %q has no matching field (or serde rename) in proto.rs", name, key)
			}
		}
	}
}

// TestRustProtoMessageTypesMatchGo keeps the t constants in step. Keys are
// normalized (case-insensitive, underscores ignored) so Rust SHOW and Go TShow
// compare equal; values must be identical.
func TestRustProtoMessageTypesMatchGo(t *testing.T) {
	rust := parseRustConsts(t)
	goConsts := parseGoConsts(t)

	for key, value := range rust {
		goValue, ok := goConsts[key]
		if !ok {
			t.Errorf("proto.rs message constant %q (value %q) has no matching T* constant in proto.go", key, value)
			continue
		}
		if goValue != value {
			t.Errorf("message type %q differs: proto.rs=%q, proto.go=%q", key, value, goValue)
		}
	}
	for key, value := range goConsts {
		if _, ok := rust[key]; !ok {
			t.Errorf("proto.go message constant %q (value %q) has no matching constant in proto.rs", key, value)
		}
	}
}

func protoPath(t *testing.T, rel ...string) string {
	t.Helper()
	parts := append([]string{"..", "..", ".."}, rel...)
	path := filepath.Join(parts...)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("cannot find %s: %v", path, err)
	}
	return path
}

var (
	rustStructRe   = regexp.MustCompile(`^pub struct (\w+) \{$`)
	rustFieldRe    = regexp.MustCompile(`^\s*pub\s+([a-z0-9_]+)\s*:`)
	rustRenameRe   = regexp.MustCompile(`rename\s*=\s*"([^"]+)"`)
	rustConstRe    = regexp.MustCompile(`^\s*pub const ([A-Z0-9_]+): &str = "([^"]+)";`)
	rustModTRe     = regexp.MustCompile(`^pub mod t \{$`)
)

func parseRustStructs(t *testing.T, names ...string) map[string]map[string]bool {
	t.Helper()
	source := readFile(t, protoPath(t, "crates", "winpaste-app", "src", "services", "ipc", "proto.rs"))
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	out := map[string]map[string]bool{}
	var current map[string]bool
	var pendingRename string
	for _, raw := range strings.Split(source, "\n") {
		line := strings.TrimRight(raw, "\r")
		if current == nil {
			if m := rustStructRe.FindStringSubmatch(line); m != nil && want[m[1]] {
				current = map[string]bool{}
				out[m[1]] = current
			}
			continue
		}
		if line == "}" {
			current = nil
			pendingRename = ""
			continue
		}
		if idx := strings.Index(line, "#[serde("); idx >= 0 {
			if m := rustRenameRe.FindStringSubmatch(line[idx:]); m != nil {
				pendingRename = m[1]
			}
		}
		if m := rustFieldRe.FindStringSubmatch(line); m != nil {
			key := m[1]
			if pendingRename != "" {
				key = pendingRename
			}
			current[key] = true
			pendingRename = ""
		}
	}
	return out
}

func parseRustConsts(t *testing.T) map[string]string {
	t.Helper()
	source := readFile(t, protoPath(t, "crates", "winpaste-app", "src", "services", "ipc", "proto.rs"))
	out := map[string]string{}
	inMod := false
	for _, raw := range strings.Split(source, "\n") {
		line := strings.TrimRight(raw, "\r")
		if rustModTRe.MatchString(line) {
			inMod = true
			continue
		}
		if !inMod {
			continue
		}
		if line == "}" {
			inMod = false
			continue
		}
		if m := rustConstRe.FindStringSubmatch(line); m != nil {
			out[normalizeKey(m[1])] = m[2]
		}
	}
	return out
}

func parseGoStructs(t *testing.T, names ...string) map[string]map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, protoPath(t, "ui", "internal", "proto", "proto.go"), nil, 0)
	if err != nil {
		t.Fatalf("parse proto.go: %v", err)
	}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	out := map[string]map[string]bool{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gen.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || !want[ts.Name.Name] {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok {
				continue
			}
			keys := map[string]bool{}
			for _, field := range st.Fields.List {
				if field.Tag == nil {
					continue
				}
				tag, err := strconv.Unquote(field.Tag.Value)
				if err != nil {
					t.Fatalf("%s: bad tag %s", ts.Name.Name, field.Tag.Value)
				}
				name := reflect.StructTag(tag).Get("json")
				name = strings.Split(name, ",")[0]
				if name == "" || name == "-" {
					continue
				}
				keys[name] = true
			}
			out[ts.Name.Name] = keys
		}
	}
	return out
}

func parseGoConsts(t *testing.T) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, protoPath(t, "ui", "internal", "proto", "proto.go"), nil, 0)
	if err != nil {
		t.Fatalf("parse proto.go: %v", err)
	}
	out := map[string]string{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if i >= len(vs.Values) || !strings.HasPrefix(name.Name, "T") || len(name.Name) < 2 {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				value, err := strconv.Unquote(lit.Value)
				if err != nil {
					continue
				}
				out[normalizeKey(strings.TrimPrefix(name.Name, "T"))] = value
			}
		}
	}
	return out
}

func normalizeKey(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, "_", ""))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}
