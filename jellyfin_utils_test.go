package main

import (
	"encoding/binary"
	"encoding/json"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWaitForDiscordReady(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	serverErr := make(chan error, 1)
	go func() {
		payload := []byte(`{"evt":"READY"}`)
		frame := make([]byte, 8+len(payload))
		binary.LittleEndian.PutUint32(frame[:4], 1)
		binary.LittleEndian.PutUint32(frame[4:8], uint32(len(payload)))
		copy(frame[8:], payload)
		_, err := server.Write(frame)
		serverErr <- err
	}()

	if err := waitForDiscordReady(client); err != nil {
		t.Fatalf("waitForDiscordReady() error = %v", err)
	}
	if err := <-serverErr; err != nil {
		t.Fatalf("mock Discord write error = %v", err)
	}
}

func TestWriteConfigTemplateCreatesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := writeConfigTemplate(path); err != nil {
		t.Fatalf("writeConfigTemplate() error = %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "\"jellyfin_url\"") {
		t.Fatalf("config template missing jellyfin_url: %s", content)
	}
	if !strings.Contains(content, "\"discord_app_id\"") {
		t.Fatalf("config template missing discord_app_id: %s", content)
	}
}

func TestMissingConfigFieldsAreReportedClearly(t *testing.T) {
	cfg := Config{}
	missing := missingConfigFields(cfg)
	if len(missing) != 4 {
		t.Fatalf("len(missing) = %d, want 4", len(missing))
	}
	if !containsString(missing, "jellyfin_url") {
		t.Fatalf("missing fields = %v, want jellyfin_url listed", missing)
	}
	if !containsString(missing, "jellyfin_token") {
		t.Fatalf("missing fields = %v, want jellyfin_token listed", missing)
	}
}

func TestGetMediaDetailsIncludesProductionYear(t *testing.T) {
	var item JellyfinSession
	item.NowPlayingItem.Name = "Example Film"
	item.NowPlayingItem.Type = "Movie"
	item.NowPlayingItem.ProductionYear = 2016

	lineOne, lineTwo, searchTitle, prodYear, _, _ := getMediaDetails(item, DefaultGenericItemText)
	if lineOne != "Example Film (2016)" {
		t.Fatalf("lineOne = %q, want %q", lineOne, "Example Film (2016)")
	}
	if lineTwo != DefaultGenericItemText {
		t.Fatalf("lineTwo = %q, want %q", lineTwo, DefaultGenericItemText)
	}
	if searchTitle != "Example Film" {
		t.Fatalf("searchTitle = %q, want %q", searchTitle, "Example Film")
	}
	if prodYear != "2016" {
		t.Fatalf("prodYear = %q, want %q", prodYear, "2016")
	}
}

func TestGetMediaDetailsUsesAlbumArtistForMusic(t *testing.T) {
	var item JellyfinSession
	item.NowPlayingItem.Name = "Example Track"
	item.NowPlayingItem.Type = "Movie"
	item.NowPlayingItem.AlbumArtist = "Example Artist"
	item.NowPlayingItem.Album = "Example Album"

	lineOne, lineTwo, searchTitle, _, _, _ := getMediaDetails(item, DefaultGenericItemText)
	if !isMusicItem(item) {
		t.Fatal("item was not recognized as music")
	}
	if lineOne != "Example Track" {
		t.Fatalf("lineOne = %q, want %q", lineOne, "Example Track")
	}
	if lineTwo != "Example Artist - Example Album" {
		t.Fatalf("lineTwo = %q, want %q", lineTwo, "Example Artist - Example Album")
	}
	if searchTitle != "Example Artist - Example Track" {
		t.Fatalf("searchTitle = %q, want %q", searchTitle, "Example Artist - Example Track")
	}
}

func TestGetMusicArtworkItemID(t *testing.T) {
	tests := []struct {
		name    string
		track   string
		album   string
		albumID string
		wantID  string
	}{
		{name: "album track uses album ID", track: "Example Track", album: "Example Album", albumID: "album-id", wantID: "album-id"},
		{name: "single uses track ID", track: "Example Single", album: "Example Single", albumID: "single-release-id", wantID: "track-id"},
		{name: "missing album ID uses track ID", track: "Example Track", album: "Example Album", wantID: "track-id"},
		{name: "missing album uses track ID", track: "Example Single", wantID: "track-id"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var item JellyfinSession
			item.NowPlayingItem.Name = test.track
			item.NowPlayingItem.Album = test.album
			item.NowPlayingItem.AlbumId = test.albumID
			if got := getMusicArtworkItemID(item, "track-id"); got != test.wantID {
				t.Errorf("getMusicArtworkItemID() = %q, want %q", got, test.wantID)
			}
		})
	}
}

func TestApplyMusicActivityText(t *testing.T) {
	var item JellyfinSession
	item.NowPlayingItem.Name = "Example Track"
	item.NowPlayingItem.Artists = []string{"Example Artist"}
	item.NowPlayingItem.Album = "Example Album"

	tests := []struct {
		name          string
		display       string
		album         string
		wantName      string
		wantDetails   string
		wantState     string
		wantImageText string
	}{
		{name: "default mode", display: DefaultMusicDisplay, album: "Example Album", wantName: "Example Artist", wantDetails: "Example Track", wantState: "Example Artist", wantImageText: "Example Album"},
		{name: "single-character album preserves hover text", display: DefaultMusicDisplay, album: "U", wantName: "Example Artist", wantDetails: "Example Track", wantState: "Example Artist", wantImageText: "U\u200b"},
		{name: "symbol album preserves hover text", display: DefaultMusicDisplay, album: "♡", wantName: "Example Artist", wantDetails: "Example Track", wantState: "Example Artist", wantImageText: "♡\u200b"},
		{name: "artist and song", display: "artist_and_song", album: "Example Album", wantName: "Example Track", wantDetails: "Example Track", wantState: "Example Artist - Example Track", wantImageText: "Example Track"},
		{name: "song only", display: "song_only", album: "Example Album", wantName: "Example Track", wantDetails: "Example Track", wantImageText: "Example Track"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			item.NowPlayingItem.Album = test.album
			activity := Activity{
				Name:   item.NowPlayingItem.Name,
				Assets: Assets{LargeText: item.NowPlayingItem.Name},
			}
			applyMusicActivityText(&activity, item, test.display)
			if activity.Name != test.wantName {
				t.Errorf("name = %q, want %q", activity.Name, test.wantName)
			}
			if activity.Details != test.wantDetails {
				t.Errorf("details = %q, want %q", activity.Details, test.wantDetails)
			}
			if activity.State != test.wantState {
				t.Errorf("state = %q, want %q", activity.State, test.wantState)
			}
			if activity.Assets.LargeText != test.wantImageText {
				t.Errorf("large text = %q, want %q", activity.Assets.LargeText, test.wantImageText)
			}
		})
	}
}

func TestDiscordActivityUsesMediaName(t *testing.T) {
	activity := Activity{
		Name:    "Example Film",
		Details: "Example Film",
		State:   DefaultGenericItemText,
		Type:    3,
		Assets:  Assets{LargeText: "Example Film"},
	}
	payload, err := json.Marshal(activity)
	if err != nil {
		t.Fatalf("json.Marshal(activity) error = %v", err)
	}
	if !strings.Contains(string(payload), "\"name\":\"Example Film\"") {
		t.Fatalf("activity payload = %s, want media title in name field", payload)
	}
}

func TestGetJellyfinArtworkItemID(t *testing.T) {
	var item JellyfinSession
	item.NowPlayingItem.Type = "Episode"
	item.NowPlayingItem.SeriesId = "series-id"

	if got := getJellyfinArtworkItemID(item, "episode-id", false); got != "series-id" {
		t.Errorf("getJellyfinArtworkItemID() = %q, want series-id", got)
	}
	if got := getJellyfinArtworkItemID(item, "episode-id", true); got != "episode-id" {
		t.Errorf("getJellyfinArtworkItemID() with episode thumbnails = %q, want episode-id", got)
	}
}

func TestImageURLForLogRedactsCredentials(t *testing.T) {
	got := imageURLForLog("https://user:password@example.com/image?api_key=secret#fragment")
	if got != "https://example.com/image" {
		t.Fatalf("imageURLForLog() = %q, want credentials and query removed", got)
	}
}

func TestGetJellyfinArtworkDoesNotIncludeCredentials(t *testing.T) {
	tests := []struct {
		name       string
		serverURL  string
		wantPrefix string
	}{
		{name: "public server", serverURL: "https://jellyfin.example.com/", wantPrefix: "https://jellyfin.example.com/Items/item-id/Images/Primary"},
		{name: "local server proxy", serverURL: "http://192.168.1.20:8096", wantPrefix: "https://wsrv.nl/?url="},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := getJellyfinArtwork(test.serverURL, "item-id")
			if !strings.HasPrefix(got, test.wantPrefix) {
				t.Fatalf("getJellyfinArtwork() = %q, want prefix %q", got, test.wantPrefix)
			}
			if test.name == "local server proxy" {
				proxyURL, err := url.Parse(got)
				if err != nil {
					t.Fatalf("url.Parse(proxy URL) error = %v", err)
				}
				if sourceURL := proxyURL.Query().Get("url"); strings.Contains(sourceURL, "api_key") {
					t.Fatalf("proxied image URL leaked credentials: %q", sourceURL)
				}
			}
			if strings.Contains(got, "api_key") || strings.Contains(got, "secret-token") {
				t.Fatalf("getJellyfinArtwork() leaked credentials: %q", got)
			}
		})
	}
}

func TestIsBufferingState(t *testing.T) {
	if !isBufferingState(true, TicksPerSecond*2, "new-item", "") {
		t.Fatal("a newly started item below 5 seconds should be buffering")
	}
	if isBufferingState(true, TicksPerSecond*2, "new-item", "new-item") {
		t.Fatal("pausing an already observed item should not be buffering")
	}
	if isBufferingState(true, TicksPerSecond*6, "new-item", "") {
		t.Fatal("a position above 5 seconds should not be buffering")
	}
	if isBufferingState(false, TicksPerSecond*2, "new-item", "") {
		t.Fatal("non-paused playback should not be buffering")
	}
	if isBufferingState(true, TicksPerSecond*2, "new-item", "old-item") {
		t.Fatal("pausing a new item after an old item was observed should not be buffering")
	}
}

func TestShouldHidePausedActivity(t *testing.T) {
	if !shouldHidePausedActivity(true, false) {
		t.Fatal("paused activity should be hidden when show_paused is false")
	}
	if shouldHidePausedActivity(true, true) {
		t.Fatal("paused activity should remain visible when show_paused is true")
	}
	if shouldHidePausedActivity(false, false) {
		t.Fatal("playing activity should not be hidden by the pause rule")
	}
}

func TestShouldDeferMissingSessionSnapshot(t *testing.T) {
	if !shouldDeferMissingSessionSnapshot(false, "", 1) {
		t.Fatal("first empty snapshot should be deferred before playback has appeared")
	}
	if shouldDeferMissingSessionSnapshot(false, "song-id", 1) {
		t.Fatal("missing snapshot should not be deferred while a previous activity is visible")
	}
	if shouldDeferMissingSessionSnapshot(false, "", 2) {
		t.Fatal("second empty snapshot should not be deferred")
	}
	if shouldDeferMissingSessionSnapshot(true, "", 1) {
		t.Fatal("snapshot with playback should not be deferred")
	}
}

func TestHasTargetPlaybackSession(t *testing.T) {
	cfg := Config{TargetUser: "admin"}
	if hasTargetPlaybackSession(nil, cfg) {
		t.Fatal("empty sessions should not be active playback")
	}

	var session JellyfinSession
	session.UserName = "admin"
	session.NowPlayingItem.Id = "track-id"
	session.NowPlayingItem.Type = "Audio"
	if !hasTargetPlaybackSession([]JellyfinSession{session}, cfg) {
		t.Fatal("target user's playing item should be active")
	}

	cfg.DisableMusic = true
	if hasTargetPlaybackSession([]JellyfinSession{session}, cfg) {
		t.Fatal("disabled music should not count as active playback")
	}
}

func TestSelectTargetSessionPrefersActiveWhenPreviousItemIsPaused(t *testing.T) {
	cfg := Config{TargetUser: "admin"}

	var music JellyfinSession
	music.UserName = "admin"
	music.NowPlayingItem.Id = "music-id"
	music.NowPlayingItem.Type = "Audio"
	music.NowPlayingItem.Name = "Song"
	music.NowPlayingItem.Artists = []string{"Artist"}
	music.PlayState.IsPaused = false

	var episode JellyfinSession
	episode.UserName = "admin"
	episode.NowPlayingItem.Id = "episode-id"
	episode.NowPlayingItem.Type = "Episode"
	episode.NowPlayingItem.Name = "Episode"
	episode.PlayState.IsPaused = true

	got := selectTargetSession([]JellyfinSession{episode, music}, cfg, "episode-id")
	if got == nil {
		t.Fatal("selectTargetSession() returned nil")
	}
	if got.NowPlayingItem.Id != "music-id" {
		t.Fatalf("selected item = %q, want music-id", got.NowPlayingItem.Id)
	}
}

func TestSelectTargetSessionPrefersMusicOverPreviouslyTrackedEpisode(t *testing.T) {
	cfg := Config{TargetUser: "admin"}

	var music JellyfinSession
	music.UserName = "admin"
	music.NowPlayingItem.Id = "music-id"
	music.NowPlayingItem.Type = "Audio"

	var episode JellyfinSession
	episode.UserName = "admin"
	episode.NowPlayingItem.Id = "episode-id"
	episode.NowPlayingItem.Type = "Episode"

	got := selectTargetSession([]JellyfinSession{episode, music}, cfg, "episode-id")
	if got == nil {
		t.Fatal("selectTargetSession() returned nil")
	}
	if got.NowPlayingItem.Id != "music-id" {
		t.Fatalf("selected item = %q, want music-id", got.NowPlayingItem.Id)
	}
}

func TestSelectTargetSessionKeepsPreviouslyTrackedActiveEpisodeWithoutMusic(t *testing.T) {
	cfg := Config{TargetUser: "admin"}

	var firstEpisode JellyfinSession
	firstEpisode.UserName = "admin"
	firstEpisode.NowPlayingItem.Id = "episode-id"
	firstEpisode.NowPlayingItem.Type = "Episode"

	var secondEpisode JellyfinSession
	secondEpisode.UserName = "admin"
	secondEpisode.NowPlayingItem.Id = "other-episode-id"
	secondEpisode.NowPlayingItem.Type = "Episode"

	got := selectTargetSession([]JellyfinSession{secondEpisode, firstEpisode}, cfg, "episode-id")
	if got == nil {
		t.Fatal("selectTargetSession() returned nil")
	}
	if got.NowPlayingItem.Id != "episode-id" {
		t.Fatalf("selected item = %q, want episode-id", got.NowPlayingItem.Id)
	}
}

func TestSelectTargetSessionPrefersActiveWhenNoPreviousItemIsPaused(t *testing.T) {
	cfg := Config{TargetUser: "admin"}

	var active JellyfinSession
	active.UserName = "admin"
	active.NowPlayingItem.Id = "active-id"
	active.NowPlayingItem.Type = "Audio"

	var paused JellyfinSession
	paused.UserName = "admin"
	paused.NowPlayingItem.Id = "paused-id"
	paused.NowPlayingItem.Type = "Episode"
	paused.PlayState.IsPaused = true

	got := selectTargetSession([]JellyfinSession{paused, active}, cfg, "previous-id")
	if got == nil {
		t.Fatal("selectTargetSession() returned nil")
	}
	if got.NowPlayingItem.Id != "active-id" {
		t.Fatalf("selected item = %q, want active-id", got.NowPlayingItem.Id)
	}
}
