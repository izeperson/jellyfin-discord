package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestFindUpdate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/releases/latest" {
			http.NotFound(response, request)
			return
		}
		_ = json.NewEncoder(response).Encode(githubRelease{
			TagName: "ci-0123456789",
			Assets: []struct {
				Name               string `json:"name"`
				BrowserDownloadURL string `json:"browser_download_url"`
				Digest             string `json:"digest"`
			}{{Name: "jellyfin-discord-linux-amd64", BrowserDownloadURL: "https://example.test/update"}},
		})
	}))
	defer server.Close()

	client := server.Client()
	asset, available, err := findUpdate(context.Background(), client, server.URL, "0123456789abcdef", time.Time{}, "linux", "amd64")
	if err != nil {
		t.Fatalf("findUpdate() error = %v", err)
	}
	if available {
		t.Fatal("findUpdate() reported an update for the current revision")
	}
	if asset.Name != "ci-0123456789" {
		t.Fatalf("findUpdate() returned release tag %q, want ci-0123456789", asset.Name)
	}

	asset, available, err = findUpdate(context.Background(), client, server.URL, "fedcba9876543210", time.Time{}, "linux", "amd64")
	if err != nil {
		t.Fatalf("findUpdate() error = %v", err)
	}
	if !available {
		t.Fatal("findUpdate() did not find the newer release")
	}
	if asset.Name != "ci-0123456789" || asset.URL != "https://example.test/update" {
		t.Fatalf("findUpdate() asset = %+v", asset)
	}
}

func TestTakeUpdateCompletionArgument(t *testing.T) {
	args := []string{"./jellyfin-discord", "-config", "config.json", "--update-complete=ci-0123456789", "-no-update"}
	filtered, release := takeUpdateCompletionArgument(args)
	if release != "ci-0123456789" {
		t.Fatalf("release = %q, want ci-0123456789", release)
	}
	want := []string{"./jellyfin-discord", "-config", "config.json", "-no-update"}
	if !reflect.DeepEqual(filtered, want) {
		t.Fatalf("filtered args = %#v, want %#v", filtered, want)
	}
}

func TestDownloadWindowsUpdateVerifiesArchiveDigest(t *testing.T) {
	executable := []byte("windows executable contents")
	var archiveData bytes.Buffer
	archive := zip.NewWriter(&archiveData)
	file, err := archive.Create("jellyfin-discord-windows-amd64.exe")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(executable); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(archiveData.Bytes())
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		_, _ = response.Write(archiveData.Bytes())
	}))
	defer server.Close()

	destination := filepath.Join(t.TempDir(), "updated.exe")
	asset := updateAsset{URL: server.URL, Digest: "sha256:" + hex.EncodeToString(digest[:])}
	if err := downloadUpdate(context.Background(), server.Client(), asset, destination, "windows"); err != nil {
		t.Fatalf("downloadUpdate() error = %v", err)
	}
	actual, err := os.ReadFile(destination)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual, executable) {
		t.Fatalf("downloaded executable = %q, want %q", actual, executable)
	}

	asset.Digest = "sha256:" + hex.EncodeToString(make([]byte, sha256.Size))
	if err := downloadUpdate(context.Background(), server.Client(), asset, destination, "windows"); err == nil {
		t.Fatal("downloadUpdate() accepted an invalid SHA-256 digest")
	}
}
