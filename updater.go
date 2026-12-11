package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"
)

const (
	updateAPIBase           = "https://api.github.com/repos/izeperson/jellyfin-discord"
	updateTimeout           = 2 * time.Minute
	updateCompleteArgPrefix = "--update-complete="
)

type githubRelease struct {
	TagName     string    `json:"tag_name"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Digest             string `json:"digest"`
	} `json:"assets"`
}

type githubCommit struct {
	SHA string `json:"sha"`
}

type updateAsset struct {
	URL    string
	Digest string
	Name   string
}

func checkAndInstallUpdate() (bool, error) {
	if runtime.GOARCH != "amd64" || (runtime.GOOS != "linux" && runtime.GOOS != "windows") {
		return false, nil
	}

	revision, buildTime := currentBuildRevision()
	if revision == "" {
		return false, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), updateTimeout)
	defer cancel()

	client := &http.Client{Timeout: updateTimeout}
	asset, available, err := findUpdate(ctx, client, updateAPIBase, revision, buildTime, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return false, err
	}
	if !available {
		if asset.Name != "" {
			logInfo("Latest release version", asset.Name)
		}
		return false, nil
	}

	executablePath, err := os.Executable()
	if err != nil {
		return false, fmt.Errorf("locating current executable: %w", err)
	}
	if resolvedPath, err := filepath.EvalSymlinks(executablePath); err == nil {
		executablePath = resolvedPath
	}
	var updateFile *os.File
	if runtime.GOOS == "windows" {
		updateFile, err = os.CreateTemp(filepath.Dir(executablePath), ".jellyfin-discord-update-*.exe")
	} else {
		updateFile, err = os.CreateTemp(filepath.Dir(executablePath), ".jellyfin-discord-update-*")
	}
	if err != nil {
		return false, fmt.Errorf("creating update file beside executable: %w", err)
	}
	updatePath := updateFile.Name()
	if err := updateFile.Close(); err != nil {
		os.Remove(updatePath)
		return false, fmt.Errorf("closing update file: %w", err)
	}
	removeUpdateFile := true
	defer func() {
		if removeUpdateFile {
			_ = os.Remove(updatePath)
		}
	}()

	if err := downloadUpdate(ctx, client, asset, updatePath, runtime.GOOS); err != nil {
		return false, err
	}
	logInfo("Update available", "Updating to release "+asset.Name)
	restartArgs := append(append([]string(nil), os.Args...), updateCompleteArgPrefix+asset.Name)
	if err := installDownloadedUpdate(executablePath, updatePath, restartArgs); err != nil {
		return false, fmt.Errorf("installing update: %w", err)
	}
	if runtime.GOOS == "windows" {
		removeUpdateFile = false
	}
	return true, nil
}

func takeUpdateCompletionArgument(args []string) ([]string, string) {
	if len(args) == 0 {
		return args, ""
	}
	filtered := make([]string, 0, len(args))
	filtered = append(filtered, args[0])
	var release string
	for _, arg := range args[1:] {
		if strings.HasPrefix(arg, updateCompleteArgPrefix) {
			release = strings.TrimPrefix(arg, updateCompleteArgPrefix)
			continue
		}
		filtered = append(filtered, arg)
	}
	return filtered, release
}

func currentBuildRevision() (string, time.Time) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "", time.Time{}
	}
	var revision string
	var buildTime time.Time
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.time":
			buildTime, _ = time.Parse(time.RFC3339, setting.Value)
		}
	}
	return revision, buildTime
}

func findUpdate(ctx context.Context, client *http.Client, apiBase, currentRevision string, buildTime time.Time, goos, goarch string) (updateAsset, bool, error) {
	release, err := getJSON[githubRelease](ctx, client, apiBase+"/releases/latest")
	if err != nil {
		return updateAsset{}, false, fmt.Errorf("checking latest GitHub release: %w", err)
	}
	if release.TagName == "" {
		return updateAsset{}, false, fmt.Errorf("latest GitHub release has no tag")
	}

	releaseRevision := ""
	if strings.HasPrefix(release.TagName, "ci-") {
		releaseRevision = strings.TrimPrefix(release.TagName, "ci-")
	} else {
		commit, err := getJSON[githubCommit](ctx, client, apiBase+"/commits/"+release.TagName)
		if err != nil {
			return updateAsset{}, false, fmt.Errorf("resolving release %s commit: %w", release.TagName, err)
		}
		releaseRevision = commit.SHA
	}
	if releaseRevision != "" && strings.HasPrefix(currentRevision, releaseRevision) {
		return updateAsset{Name: release.TagName}, false, nil
	}
	if !buildTime.IsZero() && !release.PublishedAt.IsZero() && !buildTime.Before(release.PublishedAt) {
		return updateAsset{Name: release.TagName}, false, nil
	}

	assetName := "jellyfin-discord-" + goos + "-" + goarch
	if goos == "windows" {
		assetName += ".zip"
	}
	for _, asset := range release.Assets {
		if asset.Name == assetName && asset.BrowserDownloadURL != "" {
			return updateAsset{URL: asset.BrowserDownloadURL, Digest: asset.Digest, Name: release.TagName}, true, nil
		}
	}
	return updateAsset{}, false, fmt.Errorf("release %s has no asset %q", release.TagName, assetName)
}

func getJSON[T any](ctx context.Context, client *http.Client, requestURL string) (T, error) {
	var result T
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return result, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", ClientName+"/"+ClientVersion)
	response, err := client.Do(request)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return result, fmt.Errorf("GitHub returned %s", response.Status)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&result); err != nil {
		return result, err
	}
	return result, nil
}

func downloadUpdate(ctx context.Context, client *http.Client, asset updateAsset, destination, goos string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.URL, nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", ClientName+"/"+ClientVersion)
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("downloading release asset: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading release asset: GitHub returned %s", response.Status)
	}
	if response.ContentLength > 200<<20 {
		return fmt.Errorf("release asset is unexpectedly large (%d bytes)", response.ContentLength)
	}
	assetData, err := io.ReadAll(io.LimitReader(response.Body, (200<<20)+1))
	if err != nil {
		return fmt.Errorf("reading release asset: %w", err)
	}
	if len(assetData) == 0 || len(assetData) > 200<<20 {
		return fmt.Errorf("release asset has an invalid size (%d bytes)", len(assetData))
	}
	if strings.HasPrefix(asset.Digest, "sha256:") {
		want, err := hex.DecodeString(strings.TrimPrefix(asset.Digest, "sha256:"))
		if err != nil || !bytes.Equal(sha256Bytes(assetData), want) {
			return fmt.Errorf("release asset SHA-256 digest does not match GitHub metadata")
		}
	}

	updateData := assetData
	if goos == "windows" {
		updateData, err = windowsExecutableFromZip(assetData)
		if err != nil {
			return err
		}
	}
	if err := os.WriteFile(destination, updateData, 0o700); err != nil {
		return fmt.Errorf("writing update file: %w", err)
	}
	return nil
}

func sha256Bytes(data []byte) []byte {
	digest := sha256.Sum256(data)
	return digest[:]
}

func windowsExecutableFromZip(data []byte) ([]byte, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("opening Windows update archive: %w", err)
	}
	for _, file := range archive.File {
		if filepath.Base(file.Name) != "jellyfin-discord-windows-amd64.exe" {
			continue
		}
		if file.UncompressedSize64 > 200<<20 {
			return nil, fmt.Errorf("Windows executable in archive is unexpectedly large")
		}
		reader, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("opening Windows executable in archive: %w", err)
		}
		defer reader.Close()
		return io.ReadAll(io.LimitReader(reader, 200<<20))
	}
	return nil, fmt.Errorf("Windows update archive has no executable")
}
