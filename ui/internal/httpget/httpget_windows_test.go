package httpget

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestGetAndDownload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("winpaste"))
	}))
	defer server.Close()

	body, status, err := Get(server.URL+"/release", 5*time.Second, 1024)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if status != 200 || string(body) != "winpaste" {
		t.Fatalf("Get = status %d body %q", status, body)
	}

	var downloaded bytes.Buffer
	status, err = Download(server.URL+"/installer", &downloaded, 5*time.Second)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	if status != 200 || downloaded.String() != "winpaste" {
		t.Fatalf("Download = status %d body %q", status, downloaded.String())
	}

	_, status, err = Get(server.URL+"/missing", 5*time.Second, 1024)
	if err != nil {
		t.Fatalf("Get missing: %v", err)
	}
	if status != 404 {
		t.Fatalf("missing status = %d", status)
	}
}

func TestGetRejectsOversizedBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 2048))
	}))
	defer server.Close()

	_, _, err := Get(server.URL, 5*time.Second, 1024)
	if err == nil {
		t.Fatal("Get oversized body succeeded")
	}
}
