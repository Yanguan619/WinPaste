package cli

import "strings"

func addPathEntry(raw, dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return raw
	}
	for _, entry := range strings.Split(raw, ";") {
		if pathEntryEqual(entry, dir) {
			return raw
		}
	}
	if raw == "" {
		return dir
	}
	if strings.HasSuffix(raw, ";") {
		return raw + dir
	}
	return raw + ";" + dir
}

func removePathEntry(raw, dir string) string {
	dir = strings.TrimSpace(dir)
	if raw == "" || dir == "" {
		return raw
	}
	parts := strings.Split(raw, ";")
	kept := make([]string, 0, len(parts))
	for _, entry := range parts {
		if entry != "" && pathEntryEqual(entry, dir) {
			continue
		}
		kept = append(kept, entry)
	}
	return strings.Join(kept, ";")
}

func pathEntryEqual(a, b string) bool {
	a = normalizePathEntry(a)
	b = normalizePathEntry(b)
	return a != "" && b != "" && strings.EqualFold(a, b)
}

func normalizePathEntry(entry string) string {
	entry = strings.TrimSpace(entry)
	entry = strings.Trim(entry, `"`)
	entry = strings.ReplaceAll(entry, "/", `\`)
	for len(entry) > 3 && strings.HasSuffix(entry, `\`) {
		entry = strings.TrimSuffix(entry, `\`)
	}
	return entry
}
