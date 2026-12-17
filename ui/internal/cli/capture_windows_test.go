package cli

import "testing"

func TestNormalizeProcessName(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{"geek", "geek.exe"},
		{"Geek.EXE", "geek.exe"},
		{`C:\Program Files\Geek\geek.exe`, "geek.exe"},
		{`"C:/Tools/geek"`, "geek.exe"},
	}
	for _, test := range tests {
		got, err := normalizeProcessName(test.raw)
		if err != nil {
			t.Fatalf("normalizeProcessName(%q) error = %v", test.raw, err)
		}
		if got != test.want {
			t.Fatalf("normalizeProcessName(%q) = %q, want %q", test.raw, got, test.want)
		}
	}
}

func TestSortWindowCandidates(t *testing.T) {
	candidates := []windowCandidate{
		{hwnd: 1, area: 900, visible: false, tier: candidateTier(windowCandidate{visible: false})},
		{hwnd: 2, area: 400, visible: true, owned: true, tier: candidateTier(windowCandidate{visible: true, owned: true})},
		{hwnd: 3, area: 500, visible: true, tier: candidateTier(windowCandidate{visible: true})},
		{hwnd: 4, area: 600, visible: true, tier: candidateTier(windowCandidate{visible: true})},
		{hwnd: 5, area: 1200, visible: true, tool: true, tier: candidateTier(windowCandidate{visible: true, tool: true})},
	}
	sortWindowCandidates(candidates)
	want := []uintptr{4, 3, 2, 1, 5}
	for i, hwnd := range want {
		if candidates[i].hwnd != hwnd {
			t.Fatalf("sorted hwnd[%d] = %d, want %d (all: %+v)", i, candidates[i].hwnd, hwnd, candidates)
		}
	}
}
