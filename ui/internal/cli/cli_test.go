package cli

import (
	"errors"
	"testing"
)

func TestParseCaptureArgs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want captureOptions
	}{
		{
			name: "process only",
			args: []string{"geek.exe"},
			want: captureOptions{Process: "geek.exe", Output: "shot.png"},
		},
		{
			name: "output after process",
			args: []string{"geek.exe", "--output", "shot.png"},
			want: captureOptions{Process: "geek.exe", Output: "shot.png"},
		},
		{
			name: "output before process",
			args: []string{"--output", "shots/geek.png", "geek"},
			want: captureOptions{Process: "geek", Output: "shots/geek.png"},
		},
		{
			name: "short option",
			args: []string{"geek", "-o", "geek.png"},
			want: captureOptions{Process: "geek", Output: "geek.png"},
		},
		{
			name: "long option equals",
			args: []string{"geek", "--output=geek.png"},
			want: captureOptions{Process: "geek", Output: "geek.png"},
		},
		{
			name: "option terminator",
			args: []string{"--output", "geek.png", "--", "-tool.exe"},
			want: captureOptions{Process: "-tool.exe", Output: "geek.png"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseCaptureArgs(test.args)
			if err != nil {
				t.Fatalf("parseCaptureArgs() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("parseCaptureArgs() = %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestParseCaptureArgsHelp(t *testing.T) {
	if _, err := parseCaptureArgs([]string{"--help"}); !errors.Is(err, errCaptureHelp) {
		t.Fatalf("parseCaptureArgs() error = %v, want errCaptureHelp", err)
	}
}

func TestParseCaptureArgsErrors(t *testing.T) {
	tests := [][]string{
		nil,
		{"--output"},
		{"--output="},
		{"--unknown", "geek.exe"},
		{"geek.exe", "other.exe"},
	}
	for _, args := range tests {
		if _, err := parseCaptureArgs(args); err == nil {
			t.Errorf("parseCaptureArgs(%q) succeeded, want error", args)
		}
	}
}
