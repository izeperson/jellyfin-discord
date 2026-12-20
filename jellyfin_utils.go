package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	aisenseUploadURL    = "https://aisenseapi.com/services/v1/storage"
	uguuUploadURL       = "https://uguu.se/upload"
	litterboxUploadURL  = "https://litterbox.catbox.moe/resources/internals/api.php"
	aisenseCacheTTL     = 20 * time.Hour
	uguuArtworkCacheTTL = 2 * time.Hour
	litterboxCacheTTL   = 48 * time.Hour
	litterboxExpiry     = "72h"
	maxArtworkSize      = 10 << 20
)

var artworkUploadClient = &http.Client{Timeout: 20 * time.Second}

func cachedJellyfinArtwork(itemID string) string {
	jellyfinArtworkCache.RLock()
	cached, ok := jellyfinArtworkCache.m[itemID]
	jellyfinArtworkCache.RUnlock()
	if !ok || cached.Value == "" || time.Since(cached.Timestamp) >= artworkURLCacheTTL(cached.Value) {
		return ""
	}
	return cached.Value
}

func getJellyfinItem(ctx context.Context, jellyfinURL, token, userID, itemID string) (JellyfinItem, error) {
	var item JellyfinItem
	requestURL := fmt.Sprintf("%s/Items/%s?userId=%s", strings.TrimRight(jellyfinURL, "/"), url.PathEscape(itemID), url.QueryEscape(userID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return item, err
	}
	req.Header.Set("Authorization", fmt.Sprintf("MediaBrowser Client=\"%s\", Device=\"%s\", DeviceId=\"%s\", Version=\"%s\", Token=\"%s\"",
		ClientName, DeviceName, ClientName, ClientVersion, token))
	req.Header.Set("User-Agent", ClientName+"/"+ClientVersion)
	resp, err := httpClient.Do(req)
	if err != nil {
		return item, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return item, fmt.Errorf("Jellyfin item request returned %s", resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(&item); err != nil {
		return item, err
	}
	return item, nil
}

func isItemAnime(item JellyfinSession, cfg Config) bool {
	for _, tag := range item.NowPlayingItem.Tags {
		lowerTag := strings.ToLower(tag)
		for _, at := range cfg.AnimeTags {
			if lowerTag == at {
				return true
			}
		}
	}
	return false
}

func getJellyfinArtwork(jellyfinURL, itemID string) string {
	fullUrl := fmt.Sprintf("%s/Items/%s/Images/Primary", strings.TrimRight(jellyfinURL, "/"), url.PathEscape(itemID))
	if strings.Contains(jellyfinURL, "10.") || strings.Contains(jellyfinURL, "192.168.") || strings.Contains(jellyfinURL, "127.0.0.1") || strings.Contains(jellyfinURL, "localhost") {
		logWarn("Jellyfin Artwork", "Jellyfin is on a local IP. Images might not show in Discord without a public URL.")
		proxiedURL := proxiedJellyfinArtwork(fullUrl)
		logInfoAt(5, "Jellyfin Artwork", fmt.Sprintf("Returning proxied Jellyfin artwork URL for item %s", itemID))
		return proxiedURL
	}
	logInfoAt(5, "Jellyfin Artwork", fmt.Sprintf("Returning direct Jellyfin artwork URL for item %s", itemID))
	return fullUrl
}

func getJellyfinArtworkForDiscord(cfg Config, itemID string) string {
	if cached := cachedJellyfinArtwork(itemID); cached != "" {
		return cached
	}

	ctx, cancel := context.WithTimeout(context.Background(), artworkUploadClient.Timeout)
	defer cancel()
	imageURL := fmt.Sprintf("%s/Items/%s/Images/Primary", strings.TrimRight(cfg.JellyfinURL, "/"), url.PathEscape(itemID))
	imageData, contentType, err := fetchJellyfinArtwork(ctx, cfg, imageURL)
	if err != nil {
		logWarn("Jellyfin Artwork", fmt.Sprintf("Could not fetch artwork for item %s: %v", itemID, err))
		return ""
	}

	publicURL, err := uploadArtworkToAISense(ctx, imageData, contentType)
	if err != nil {
		logWarn("Jellyfin Artwork", fmt.Sprintf("AISENSE upload failed for item %s: %v; trying Litterbox.", itemID, err))
		publicURL, err = uploadArtworkToLitterbox(ctx, imageData, contentType)
		if err != nil {
			logWarn("Jellyfin Artwork", fmt.Sprintf("Litterbox upload failed for item %s: %v; trying Uguu.", itemID, err))
			publicURL, err = uploadArtworkToUguu(ctx, imageData, contentType)
			if err != nil {
				logWarn("Jellyfin Artwork", fmt.Sprintf("Could not upload artwork for item %s to Uguu: %v", itemID, err))
				return ""
			}
		}
	}
	if !isDisplayableHostedImage(ctx, publicURL) {
		logWarn("Jellyfin Artwork", fmt.Sprintf("Uploaded artwork URL is not a displayable image: %s", imageURLForLog(publicURL)))
		return ""
	}

	jellyfinArtworkCache.Lock()
	jellyfinArtworkCache.m[itemID] = struct {
		Value     string
		Timestamp time.Time
	}{Value: publicURL, Timestamp: time.Now()}
	jellyfinArtworkCache.Unlock()
	uploadHost, _ := url.Parse(publicURL)
	logInfo("Jellyfin Artwork", fmt.Sprintf("Uploaded artwork for item %s to %s", itemID, uploadHost.Hostname()))
	return publicURL
}

func jellyfinArtworkNeedsRefresh(itemID, imageURL string) bool {
	if !isTemporaryArtworkURL(imageURL) {
		return false
	}
	jellyfinArtworkCache.RLock()
	cached, ok := jellyfinArtworkCache.m[itemID]
	jellyfinArtworkCache.RUnlock()
	return !ok || time.Since(cached.Timestamp) >= artworkURLCacheTTL(cached.Value)
}

func artworkURLCacheTTL(rawURL string) time.Duration {
	if isAISenseURL(rawURL) {
		return aisenseCacheTTL
	}
	if isUguuURL(rawURL) {
		return uguuArtworkCacheTTL
	}
	return litterboxCacheTTL
}

func uploadArtworkToAISense(ctx context.Context, imageData []byte, contentType string) (string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	filePart, err := writer.CreateFormFile("file", "jellyfin-artwork"+extensionForImage(contentType))
	if err != nil {
		return "", err
	}
	if _, err := filePart.Write(imageData); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, aisenseUploadURL, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("User-Agent", ClientName+"/"+ClientVersion)
	resp, err := artworkUploadClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("AISENSE returned %s: %s", resp.Status, strings.TrimSpace(string(message)))
	}
	var result struct {
		StorageURL string `json:"storage_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return "", fmt.Errorf("could not decode AISENSE response: %w", err)
	}
	if !isAISenseURL(result.StorageURL) {
		return "", fmt.Errorf("AISENSE response did not contain a valid storage URL")
	}
	return result.StorageURL, nil
}

func extensionForImage(contentType string) string {
	switch contentType {
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		return ".jpg"
	}
}

func fetchJellyfinArtwork(ctx context.Context, cfg Config, imageURL string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", jellyfinAuthorization(cfg))
	req.Header.Set("User-Agent", ClientName+"/"+ClientVersion)
	resp, err := artworkUploadClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("Jellyfin returned %s", resp.Status)
	}
	contentType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(contentType, "image/") {
		return nil, "", fmt.Errorf("Jellyfin returned non-image content type %q", resp.Header.Get("Content-Type"))
	}
	imageData, err := io.ReadAll(io.LimitReader(resp.Body, maxArtworkSize+1))
	if err != nil {
		return nil, "", err
	}
	if len(imageData) == 0 || len(imageData) > maxArtworkSize {
		return nil, "", fmt.Errorf("image size is outside the supported range")
	}
	return imageData, contentType, nil
}

func uploadArtworkToUguu(ctx context.Context, imageData []byte, contentType string) (string, error) {
	extension := ".jpg"
	switch contentType {
	case "image/png":
		extension = ".png"
	case "image/webp":
		extension = ".webp"
	case "image/gif":
		extension = ".gif"
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	filePart, err := writer.CreateFormFile("files[]", "jellyfin-artwork"+extension)
	if err != nil {
		return "", err
	}
	if _, err := filePart.Write(imageData); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uguuUploadURL, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("User-Agent", ClientName+"/"+ClientVersion)
	resp, err := artworkUploadClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("Uguu returned %s", resp.Status)
	}

	var result struct {
		Files []struct {
			URL string `json:"url"`
		} `json:"files"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return "", fmt.Errorf("could not decode Uguu response: %w", err)
	}
	if len(result.Files) == 0 || !isUguuURL(result.Files[0].URL) {
		return "", fmt.Errorf("Uguu response did not contain a valid file URL")
	}
	return result.Files[0].URL, nil
}

func uploadArtworkToLitterbox(ctx context.Context, imageData []byte, contentType string) (string, error) {
	extension := ".jpg"
	switch contentType {
	case "image/png":
		extension = ".png"
	case "image/webp":
		extension = ".webp"
	case "image/gif":
		extension = ".gif"
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("reqtype", "fileupload"); err != nil {
		return "", err
	}
	if err := writer.WriteField("time", litterboxExpiry); err != nil {
		return "", err
	}
	filePart, err := writer.CreateFormFile("fileToUpload", "jellyfin-artwork"+extension)
	if err != nil {
		return "", err
	}
	if _, err := filePart.Write(imageData); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, litterboxUploadURL, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("User-Agent", ClientName+"/"+ClientVersion)
	resp, err := artworkUploadClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("Litterbox returned %s", resp.Status)
	}
	link, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	publicURL := strings.TrimSpace(string(link))
	if !isTemporaryArtworkURL(publicURL) {
		return "", fmt.Errorf("Litterbox response did not contain a valid file URL")
	}
	return publicURL, nil
}

func isUguuURL(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "uguu.se" || strings.HasSuffix(host, ".uguu.se")
}

func isAISenseURL(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "aisenseapi.com" || strings.HasSuffix(host, ".aisenseapi.com")
}

func isTemporaryArtworkURL(rawURL string) bool {
	if isUguuURL(rawURL) || isAISenseURL(rawURL) {
		return true
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "https" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "litter.catbox.moe" || host == "litterbox.catbox.moe"
}

func isDisplayableHostedImage(ctx context.Context, imageURL string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imageURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", ClientName+"/"+ClientVersion)
	req.Header.Set("Range", "bytes=0-0")
	resp, err := artworkUploadClient.Do(req)
	if err != nil {
		logWarn("Jellyfin Artwork", fmt.Sprintf("Could not verify uploaded image URL: %v", err))
		return false
	}
	defer resp.Body.Close()
	return isImageResponse(resp) && !strings.Contains(strings.ToLower(resp.Header.Get("Content-Disposition")), "attachment")
}

func proxiedJellyfinArtwork(imageURL string) string {
	return fmt.Sprintf("https://wsrv.nl/?url=%s&w=512&h=512&fit=cover", url.QueryEscape(imageURL))
}

func makeJellyfinArtworkDisplayable(imageURL string) string {
	req, err := http.NewRequest(http.MethodHead, imageURL, nil)
	if err != nil {
		return imageURL
	}
	req.Header.Set("User-Agent", ClientName+"/"+ClientVersion)
	resp, err := httpClient.Do(req)
	if err != nil {
		return imageURL
	}
	defer resp.Body.Close()

	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Disposition")), "attachment") {
		proxiedURL := proxiedJellyfinArtwork(imageURL)
		proxyReq, err := http.NewRequest(http.MethodHead, proxiedURL, nil)
		if err != nil {
			return imageURL
		}
		proxyReq.Header.Set("User-Agent", ClientName+"/"+ClientVersion)
		proxyResp, err := httpClient.Do(proxyReq)
		if err != nil {
			logWarn("Jellyfin Artwork", fmt.Sprintf("Image proxy request failed; using the original image URL: %v", err))
			return imageURL
		}
		defer proxyResp.Body.Close()
		if isImageResponse(proxyResp) {
			logInfoAt(5, "Jellyfin Artwork", "Jellyfin serves this image as an attachment; using the image proxy for Discord display.")
			return proxiedURL
		}
		logWarn("Jellyfin Artwork", fmt.Sprintf("Image proxy returned %s with content type %q; using the original image URL.", proxyResp.Status, proxyResp.Header.Get("Content-Type")))
	}
	return imageURL
}

func imageURLForLog(imageURL string) string {
	parsed, err := url.Parse(imageURL)
	if err != nil {
		return "<invalid URL>"
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	return parsed.String()
}

func getMusicArtworkItemID(item JellyfinSession, currentID string) string {
	track := strings.TrimSpace(item.NowPlayingItem.Name)
	album := strings.TrimSpace(item.NowPlayingItem.Album)
	if album == "" || strings.EqualFold(album, track) {
		return currentID
	}
	if item.NowPlayingItem.AlbumId != "" {
		return item.NowPlayingItem.AlbumId
	}
	if item.NowPlayingItem.ParentId != "" {
		return item.NowPlayingItem.ParentId
	}
	return currentID
}

func getJellyfinArtworkItemID(item JellyfinSession, currentID string, episodeThumbnails bool) string {
	if item.NowPlayingItem.Type == "Episode" && !episodeThumbnails && item.NowPlayingItem.SeriesId != "" {
		return item.NowPlayingItem.SeriesId
	}
	return currentID
}

func isValidImageURL(imageURL string) bool {
	if imageURL == "" {
		return false
	}
	start := time.Now()
	req, err := http.NewRequest("HEAD", imageURL, nil)
	if err != nil {
		logWarn("Validation", fmt.Sprintf("Failed to create HEAD request for %s: %v", imageURLForLog(imageURL), err))
		return false
	}
	req.Header.Set("User-Agent", ClientName+"/"+ClientVersion)
	resp, err := httpClient.Do(req)
	if err == nil {
		valid := isImageResponse(resp)
		resp.Body.Close()
		if valid {
			return true
		}
	}

	// Some reverse proxies reject HEAD but serve the same URL with GET.
	getReq, err := http.NewRequest("GET", imageURL, nil)
	if err != nil {
		logWarn("Validation", fmt.Sprintf("Failed to create GET request for %s: %v", imageURL, err))
		return false
	}
	getReq.Header.Set("User-Agent", ClientName+"/"+ClientVersion)
	getReq.Header.Set("Range", "bytes=0-0")
	getResp, err := httpClient.Do(getReq)
	if err != nil {
		logWarn("Validation", fmt.Sprintf("GET request failed for %s: %v", imageURLForLog(imageURL), err))
		return false
	}
	defer getResp.Body.Close()
	if isImageResponse(getResp) {
		return true
	}

	duration := time.Since(start).Truncate(time.Millisecond)
	logWarn("Validation", fmt.Sprintf("URL %s returned status %d with content type %q in %v", imageURLForLog(imageURL), getResp.StatusCode, getResp.Header.Get("Content-Type"), duration))
	return false
}

func isImageResponse(resp *http.Response) bool {
	return resp.StatusCode >= 200 && resp.StatusCode < 300 && strings.HasPrefix(resp.Header.Get("Content-Type"), "image/")
}

func isMusicItem(item JellyfinSession) bool {
	return item.NowPlayingItem.Type == "Audio" ||
		item.NowPlayingItem.Type == "MusicVideo" ||
		len(item.NowPlayingItem.Artists) > 0 ||
		item.NowPlayingItem.AlbumArtist != ""
}

func getMusicArtist(item JellyfinSession) string {
	if len(item.NowPlayingItem.Artists) > 0 {
		return item.NowPlayingItem.Artists[0]
	}
	return item.NowPlayingItem.AlbumArtist
}

func discordAssetText(text string) string {
	length := utf8.RuneCountInString(text)
	if length == 1 {
		return text + "\u200b"
	}
	if length >= 2 && length <= 128 {
		return text
	}
	return ""
}

func applyMusicActivityText(activity *Activity, item JellyfinSession, display string) {
	track := item.NowPlayingItem.Name
	artist := getMusicArtist(item)
	activity.Assets.LargeText = ""
	switch display {
	case "artist_and_song":
		activity.Details = track
		activity.Assets.LargeText = discordAssetText(track)
		if artist != "" {
			activity.State = fmt.Sprintf("%s - %s", artist, track)
		}
	case "song_only":
		activity.Details = track
		activity.Assets.LargeText = discordAssetText(track)
	default:
		activity.Details = track
		if artist != "" {
			activity.Name = artist
		}
		activity.State = artist
		activity.Assets.LargeText = discordAssetText(item.NowPlayingItem.Album)
	}
}

func getMediaDetails(item JellyfinSession, genericText string) (lineOne, lineTwo, searchTitle, prodYear string, sNum, eNum float64) {
	if item.NowPlayingItem.ProductionYear > 0 {
		prodYear = fmt.Sprintf("%.0f", item.NowPlayingItem.ProductionYear)
	}
	if isMusicItem(item) {
		artistName := getMusicArtist(item)
		album := item.NowPlayingItem.Album
		track := item.NowPlayingItem.Name
		lineOne = track
		if artistName != "" && album != "" {
			lineTwo = fmt.Sprintf("%s - %s", artistName, album)
		} else if artistName != "" {
			lineTwo = artistName
		} else {
			lineTwo = DefaultGenericItemText
		}
		if artistName != "" {
			searchTitle = fmt.Sprintf("%s - %s", artistName, track)
		} else {
			searchTitle = track
		}
		return
	}

	switch item.NowPlayingItem.Type {
	case "Episode":
		seriesName := item.NowPlayingItem.SeriesName
		epName := item.NowPlayingItem.Name
		sNum = item.NowPlayingItem.ParentIndexNumber
		eNum = item.NowPlayingItem.IndexNumber
		lineOne = seriesName
		lineTwo = fmt.Sprintf("S%.0f - E%.0f: %s", sNum, eNum, epName)
		searchTitle = seriesName
	default:
		lineOne = item.NowPlayingItem.Name
		if prodYear != "" {
			lineOne = fmt.Sprintf("%s (%s)", lineOne, prodYear)
		}
		lineTwo = genericText
		searchTitle = item.NowPlayingItem.Name
	}
	return
}

func isBufferingState(isPaused bool, posTicks float64, currentID string, lastItemID string) bool {
	if !isPaused || posTicks >= TicksPerSecond*5 {
		return false
	}
	return currentID != "" && lastItemID == ""
}

func shouldHidePausedActivity(isPaused, showPaused bool) bool {
	return isPaused && !showPaused
}

func shouldDeferMissingSessionSnapshot(hasPlayback bool, lastItemID string, missingSnapshots int) bool {
	return !hasPlayback && lastItemID == "" && missingSnapshots < 2
}

func hasTargetPlaybackSession(sessions []JellyfinSession, cfg Config) bool {
	for _, session := range sessions {
		if session.UserName == cfg.TargetUser && session.NowPlayingItem.Id != "" {
			if isMusicItem(session) && cfg.DisableMusic {
				continue
			}
			return true
		}
	}
	return false
}

func selectTargetSession(sessions []JellyfinSession, cfg Config, lastItemID string) *JellyfinSession {
	var firstPaused *JellyfinSession
	var firstActive *JellyfinSession
	var firstActiveMusic *JellyfinSession
	var previousActive *JellyfinSession
	var previousPaused *JellyfinSession

	for i := range sessions {
		item := &sessions[i]
		if item.UserName != cfg.TargetUser || item.NowPlayingItem.Id == "" {
			continue
		}
		if isMusicItem(*item) && cfg.DisableMusic {
			continue
		}
		if item.PlayState.IsPaused {
			if firstPaused == nil {
				firstPaused = item
			}
			if lastItemID != "" && item.NowPlayingItem.Id == lastItemID {
				previousPaused = item
			}
		} else {
			if item.NowPlayingItem.Id == lastItemID {
				previousActive = item
			}
			if firstActive == nil {
				firstActive = item
			}
			if firstActiveMusic == nil && isMusicItem(*item) {
				firstActiveMusic = item
			}
		}
	}

	if previousActive != nil && isMusicItem(*previousActive) {
		return previousActive
	}
	if firstActiveMusic != nil {
		return firstActiveMusic
	}
	if previousActive != nil {
		return previousActive
	}
	if firstActive != nil {
		return firstActive
	}
	if previousPaused != nil {
		return previousPaused
	}
	return firstPaused
}
