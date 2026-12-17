package cli

import "testing"

func TestAddPathEntry(t *testing.T) {
	const dir = `C:\Users\me\AppData\Local\Programs\WinPaste\bin`
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"empty", "", dir},
		{"append", `C:\Windows`, `C:\Windows;` + dir},
		{"trailing separator", `C:\Windows;`, `C:\Windows;` + dir},
		{"already present", `C:\Windows;` + dir + `;C:\Tools`, `C:\Windows;` + dir + `;C:\Tools`},
		{"case insensitive", `c:\windows;C:\USERS\ME\APPDATA\LOCAL\PROGRAMS\WINPASTE\BIN\`, `c:\windows;C:\USERS\ME\APPDATA\LOCAL\PROGRAMS\WINPASTE\BIN\`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := addPathEntry(test.raw, dir); got != test.want {
				t.Fatalf("addPathEntry() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestRemovePathEntry(t *testing.T) {
	const dir = `C:\Users\me\AppData\Local\Programs\WinPaste\bin`
	raw := `C:\Windows;"c:\users\me\appdata\local\programs\winpaste\bin\";C:\Tools`
	want := `C:\Windows;C:\Tools`
	if got := removePathEntry(raw, dir); got != want {
		t.Fatalf("removePathEntry() = %q, want %q", got, want)
	}
	if got := removePathEntry(`C:\Windows;C:\Tools`, dir); got != `C:\Windows;C:\Tools` {
		t.Fatalf("removePathEntry() changed unrelated PATH: %q", got)
	}
}
