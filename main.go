package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

const (
	ColorReset               = "\033[0m"
	ColorGreen               = "\033[32m"
	ColorYellow              = "\033[33m"
	ColorRed                 = "\033[31m"
	PauseIconURL             = "https://raw.githubusercontent.com/google/material-design-icons/master/png/av/pause/materialicons/48dp/2x/baseline_pause_black_48dp.png"
	PlaceholderImageURL      = ""
	TicksPerSecond           = 10000000
	SeekThresholdSeconds     = 5
	ClientName               = "Jellyfin-Discord-RPC"
	ClientVersion            = "1.1.0"
	DeviceName               = "Go-Backend"
	CacheTTL                 = 24 * time.Hour
	SessionsFallbackInterval = time.Minute
	pendingArtworkPoster     = "\x00jellyfin-artwork-pending"
	failedArtworkPoster      = "\x00jellyfin-artwork-failed"
)

type jellyfinArtworkResult struct {
	ArtworkID  string
	URL        string
	Generation uint64
	Duration   time.Duration
}

func artworkJobKey(generation uint64, artworkID string) string {
	return fmt.Sprintf("%d:%s", generation, artworkID)
}

func queueJellyfinArtwork(cfg Config, artworkID string, generation uint64, results chan<- jellyfinArtworkResult, pending map[string]bool) {
	jobKey := artworkJobKey(generation, artworkID)
	if artworkID == "" || pending[jobKey] {
		return
	}
	pending[jobKey] = true
	go func() {
		started := time.Now()
		artworkURL := getJellyfinArtworkForDiscord(cfg, artworkID)
		results <- jellyfinArtworkResult{
			ArtworkID:  artworkID,
			URL:        artworkURL,
			Generation: generation,
			Duration:   time.Since(started),
		}
	}()
}

var httpClient = &http.Client{
	Timeout: 3 * time.Second,
}

var tmdbSearchCache = struct {
	sync.RWMutex
	m map[string]struct {
		PosterURL string
		TMDBID    int
		Timestamp time.Time
	}
}{m: make(map[string]struct {
	PosterURL string
	TMDBID    int
	Timestamp time.Time
})}

var tmdbEpisodeStillCache = struct {
	sync.RWMutex
	m map[string]struct {
		Value     string
		Timestamp time.Time
	}
}{m: make(map[string]struct {
	Value     string
	Timestamp time.Time
})}

var anilistSearchCache = struct {
	sync.RWMutex
	m map[string]struct {
		PosterURL string
		Score     string
		SiteURL   string
		Timestamp time.Time
	}
}{m: make(map[string]struct {
	PosterURL string
	Score     string
	SiteURL   string
	Timestamp time.Time
})}

var omdbRatingsCache = struct {
	sync.RWMutex
	m map[string]struct {
		Value     string
		Timestamp time.Time
	}
}{m: make(map[string]struct {
	Value     string
	Timestamp time.Time
})}

var jellyfinArtworkCache = struct {
	sync.RWMutex
	m map[string]struct {
		Value     string
		Timestamp time.Time
	}
}{m: make(map[string]struct {
	Value     string
	Timestamp time.Time
})}

func updateActivity(drpc *DiscordRPC, cfg Config, sessions []JellyfinSession, snapshotReceivedAt time.Time, snapshotSource string, lastItemID *string, lastPlayState *bool, lastPosTicks *float64, lastUpdateTime *time.Time, lastPoster *string, lastRatings *string, lastTMDBID *int, lastAniListURL *string, lastBuffering *bool, lastArtworkID *string, currentActivity *Activity, artworkResults chan<- jellyfinArtworkResult, pendingArtwork map[string]bool, artworkGeneration uint64) bool {
	updateStarted := time.Now()
	var metadataDuration time.Duration
	var artworkSearchDuration time.Duration
	var lineOne, lineTwo, searchTitle, currentID, prodYear string
	var posTicks, runTimeTicks float64
	isPaused := false
	var sNum, eNum float64
	var isAudio bool
	var targetItem *JellyfinSession

	if drpc == nil {
		return false
	}

	targetItem = selectTargetSession(sessions, cfg, *lastItemID)
	if targetItem != nil {
		isPaused = targetItem.PlayState.IsPaused
		posTicks = targetItem.PlayState.PositionTicks
		currentID = targetItem.NowPlayingItem.Id
		runTimeTicks = targetItem.NowPlayingItem.RunTimeTicks
		isAudio = isMusicItem(*targetItem)
		lineOne, lineTwo, searchTitle, prodYear, sNum, eNum = getMediaDetails(*targetItem, cfg.GenericItemText)
	}

	if targetItem != nil && currentID != *lastItemID {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		metadataStarted := time.Now()
		fullItem, err := getJellyfinItem(ctx, cfg.JellyfinURL, cfg.JellyfinToken, targetItem.UserId, currentID)
		metadataDuration = time.Since(metadataStarted)
		cancel()
		if err != nil {
			logWarn("Jellyfin item metadata request failed", err.Error())
		} else {
			targetItem.NowPlayingItem = fullItem
			lineOne, lineTwo, searchTitle, prodYear, sNum, eNum = getMediaDetails(*targetItem, cfg.GenericItemText)
			isAudio = isMusicItem(*targetItem)
			logInfoAt(2, "Jellyfin item", fmt.Sprintf("Type=%s, Artists=%v, AlbumArtist=%s, ProviderIds=%v", fullItem.Type, fullItem.Artists, fullItem.AlbumArtist, fullItem.ProviderIds))
		}
	}
	*lastArtworkID = ""
	if targetItem != nil && currentID != "" {
		*lastArtworkID = currentID
		if isAudio {
			*lastArtworkID = getMusicArtworkItemID(*targetItem, currentID)
		} else {
			*lastArtworkID = getJellyfinArtworkItemID(*targetItem, currentID, cfg.EpisodeThumbnails)
		}
	}

	isBuffering := isBufferingState(isPaused, posTicks, currentID, *lastItemID)
	if currentID != "" && (currentID != *lastItemID || isPaused != *lastPlayState) {
		var sessionStates []string
		for _, session := range sessions {
			if session.NowPlayingItem.Id != "" {
				sessionStates = append(sessionStates, fmt.Sprintf("user=%q device=%q session=%s type=%s item=%q id=%s paused=%t position=%d last_activity=%s", session.UserName, session.DeviceName, session.Id, session.NowPlayingItem.Type, session.NowPlayingItem.Name, session.NowPlayingItem.Id, session.PlayState.IsPaused, int64(session.PlayState.PositionTicks), session.LastActivityDate.Format(time.RFC3339)))
			}
		}
		logInfoAt(2, "Jellyfin playback state", fmt.Sprintf("target_user=%q selected=%s paused=%t show_paused=%t sessions=%v", cfg.TargetUser, currentID, isPaused, cfg.ShowPaused, sessionStates))
	}
	now := time.Now()
	refreshArtwork := false
	if targetItem != nil && currentID != "" {
		artworkID := currentID
		if isAudio {
			artworkID = getMusicArtworkItemID(*targetItem, currentID)
		} else {
			artworkID = getJellyfinArtworkItemID(*targetItem, currentID, cfg.EpisodeThumbnails)
		}
		refreshArtwork = jellyfinArtworkNeedsRefresh(artworkID, *lastPoster)
	}
	elapsedTicks := float64(now.Sub(*lastUpdateTime).Seconds()) * TicksPerSecond
	expectedPosTicks := *lastPosTicks
	if !*lastPlayState && *lastItemID != "" {
		expectedPosTicks += elapsedTicks
	}
	posDiff := posTicks - expectedPosTicks
	skipped := (posDiff > TicksPerSecond*SeekThresholdSeconds || posDiff < -TicksPerSecond*SeekThresholdSeconds) && currentID == *lastItemID && *lastPosTicks != 0

	var startUnix, endUnix int64
	if currentID != "" && !isPaused && runTimeTicks > 0 {
		startUnix = time.Now().Unix() - int64(posTicks/TicksPerSecond)
		endUnix = startUnix + int64(runTimeTicks/TicksPerSecond)
	}

	if currentID != "" {
		if shouldHidePausedActivity(isPaused, cfg.ShowPaused) {
			if *lastPlayState != isPaused || *lastBuffering != isBuffering {
				if err := drpc.ClearActivity(); err == nil {
					*lastItemID = currentID
					*lastPosTicks = 0
					*lastPoster = ""
					*lastArtworkID = ""
					*currentActivity = Activity{}
					*lastBuffering = isBuffering
					*lastUpdateTime = now
					*lastAniListURL = ""
					*lastPlayState = isPaused
					logInfoAt(1, "Playback paused (Status hidden):", lineOne)
				} else {
					logWarn("Failed to clear Discord activity (paused/hidden):", err.Error())
					drpc.Close()
					return true
				}
			}
		} else if currentID != *lastItemID || isPaused != *lastPlayState || skipped || isBuffering != *lastBuffering || refreshArtwork {
			if currentID != *lastItemID || *lastPoster == "" || refreshArtwork {
				artworkSearchStarted := time.Now()
				var poster string
				var tmdbID int
				var ratings string
				var aniListURL string
				isAnime := isItemAnime(*targetItem, cfg)

				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()

				if cfg.FallbackArtwork {
					artworkID := *lastArtworkID
					jellyfinURL := cachedJellyfinArtwork(artworkID)
					if jellyfinURL != "" {
						poster = jellyfinURL
						logInfo("Search", fmt.Sprintf("Using uploaded Jellyfin artwork: %s", imageURLForLog(poster)))
					} else {
						queueJellyfinArtwork(cfg, artworkID, artworkGeneration, artworkResults, pendingArtwork)
					}
				}

				if poster == "" && isAudio {
					artistName := getMusicArtist(*targetItem)
					albumName := targetItem.NowPlayingItem.Album

					type searchReq struct {
						fn    func(context.Context, string, string) string
						query string
					}
					var requests []searchReq
					seen := make(map[string]bool)
					addReq := func(f func(context.Context, string, string) string, q string, prefix string) {
						key := prefix + q
						if q != "" && !seen[key] {
							requests = append(requests, searchReq{f, q})
							seen[key] = true
						}
					}

					if artistName != "" && lineOne != "" {
						addReq(func(c context.Context, q string, a string) string {
							return searchLastFM(c, "", a, q)
						}, lineOne, "lastfm:")
					}

					if artistName != "" && albumName != "" {
						addReq(searchiTunes, artistName+" "+albumName, "itunes:")
					}
					addReq(searchiTunes, searchTitle, "itunes:")
					if albumName != "" {
						addReq(searchiTunes, albumName, "itunes:")
					}
					addReq(searchiTunes, lineOne, "itunes:")

					if artistName != "" && albumName != "" {
						addReq(searchMusicBrainz, artistName+" "+albumName, "mb:")
					}
					addReq(searchMusicBrainz, searchTitle, "mb:")
					if albumName != "" {
						addReq(searchMusicBrainz, albumName, "mb:")
					}
					addReq(searchMusicBrainz, lineOne, "mb:")

					type res struct {
						idx int
						url string
					}
					c := make(chan res, len(requests))
					for i, req := range requests {
						go func(idx int, r searchReq) {
							c <- res{idx, r.fn(ctx, r.query, artistName)}
						}(i, req)
					}

					results := make([]string, len(requests))

					for finished := 0; finished < len(requests); {
						select {
						case r := <-c:
							results[r.idx] = r.url
							finished++
							if r.idx == 0 && r.url != "" {
								cancel()
								goto audioFound
							}
						case <-ctx.Done():
							goto audioFound
						}
					}
				audioFound:
					for _, r := range results {
						if r != "" {
							poster = r
							break
						}
					}
				} else if poster == "" {
					type videoResult struct {
						idx    int
						poster string
						url    string
						id     int
					}
					resultsChan := make(chan videoResult, 3)
					var wg sync.WaitGroup

					if cfg.AnilistEnabled && isAnime {
						wg.Add(1)
						go func() {
							defer wg.Done()
							p, _, u := searchAniList(ctx, searchTitle)
							resultsChan <- videoResult{idx: 0, poster: p, url: u}
						}()
					}

					tid, hasTID := targetItem.NowPlayingItem.ProviderIds["Tmdb"]
					if cfg.TMDBAPIKey != "" && hasTID && tid != "" && (targetItem.NowPlayingItem.Type == "Movie" || targetItem.NowPlayingItem.Type == "Series" || targetItem.NowPlayingItem.Type == "Episode") {
						wg.Add(1)
						go func() {
							defer wg.Done()
							p := getTMDBPosterByID(ctx, cfg.TMDBAPIKey, tid, targetItem.NowPlayingItem.Type)
							var id int
							fmt.Sscanf(tid, "%d", &id)
							resultsChan <- videoResult{idx: 1, poster: p, id: id}
						}()
					}

					if cfg.TMDBAPIKey != "" {
						wg.Add(1)
						go func() {
							defer wg.Done()
							p, id := searchTMDB(ctx, cfg.TMDBAPIKey, searchTitle, prodYear, targetItem.NowPlayingItem.Type)
							resultsChan <- videoResult{idx: 2, poster: p, id: id}
						}()
					}

					go func() {
						wg.Wait()
						close(resultsChan)
					}()

					videoResults := make(map[int]videoResult)

				collectVideo:
					for {
						select {
						case res, ok := <-resultsChan:
							if !ok {
								break collectVideo
							}
							videoResults[res.idx] = res
							if res.idx == 0 && res.poster != "" {
								cancel()
								break collectVideo
							}
						case <-ctx.Done():
							break collectVideo
						}
					}

					for i := 0; i <= 2; i++ {
						if res, ok := videoResults[i]; ok {
							if tmdbID == 0 {
								tmdbID = res.id
							}
							if aniListURL == "" && res.url != "" {
								aniListURL = res.url
							}
							if poster == "" && res.poster != "" {
								poster = res.poster
								logInfo("Search", fmt.Sprintf("Video search successful (Source %d), poster: %s", i, poster))
							}
						}
					}

					if poster == "" && cfg.EpisodeThumbnails && sNum > 0 && eNum > 0 && tmdbID != 0 {
						if still := getTMDBEpisodeStill(ctx, cfg.TMDBAPIKey, tmdbID, sNum, eNum); still != "" {
							poster = still
						}
					}
				}

				if poster == "" {
					logInfo("Image Fetch", "External image providers failed, falling back to Jellyfin artwork.")
					imageID := *lastArtworkID

					if cached := cachedJellyfinArtwork(imageID); cached != "" {
						poster = cached
					} else {
						logInfo("Search", "External providers failed, falling back to Jellyfin artwork.")
						queueJellyfinArtwork(cfg, imageID, artworkGeneration, artworkResults, pendingArtwork)
					}
				}

				if poster == "" {
					poster = PlaceholderImageURL
				}

				if !isAudio {
					ratings = getRatings(cfg.OMDBAPIKey, searchTitle, prodYear)
				}

				if poster == "" {
					if PlaceholderImageURL != "" {
						logWarn("Search", fmt.Sprintf("No image found for: %s. Using placeholder.", lineOne))
					} else {
						logWarn("Search", fmt.Sprintf("No image found for: %s. Using Discord default.", lineOne))
					}
				}

				if poster == "" && *lastArtworkID != "" && pendingArtwork[artworkJobKey(artworkGeneration, *lastArtworkID)] {
					poster = pendingArtworkPoster
				}
				*lastPoster = poster
				*lastRatings = ratings
				*lastTMDBID = tmdbID
				*lastAniListURL = aniListURL
				artworkSearchDuration = time.Since(artworkSearchStarted)
			}

			largeImage := *lastPoster
			if largeImage == pendingArtworkPoster || largeImage == failedArtworkPoster {
				largeImage = ""
			}
			activity := Activity{
				Name: lineOne,
				Assets: Assets{
					LargeImage: largeImage,
					LargeText:  lineOne,
				},
				Type: 3,
			}

			if cfg.EnableButtons {
				if cfg.PublicJellyfinURL != "" {
					jellyfinLink := fmt.Sprintf("%s/web/index.html#!/details?id=%s", cfg.PublicJellyfinURL, currentID)
					activity.Buttons = append(activity.Buttons, Button{Label: "View on Jellyfin", Url: jellyfinLink})
				}

				if !isAudio {
					isAnime := isItemAnime(*targetItem, cfg)
					if isAnime && *lastAniListURL != "" {
						if len(activity.Buttons) < 2 {
							activity.Buttons = append(activity.Buttons, Button{Label: "View on AniList", Url: *lastAniListURL})
						}
					} else if *lastTMDBID != 0 {
						tmdbType := "movie"
						if targetItem.NowPlayingItem.Type == "Series" || targetItem.NowPlayingItem.Type == "Episode" {
							tmdbType = "tv"
						}
						tmdbLink := fmt.Sprintf("https://www.themoviedb.org/%s/%d", tmdbType, *lastTMDBID)
						if len(activity.Buttons) < 2 {
							activity.Buttons = append(activity.Buttons, Button{Label: "View on TMDB", Url: tmdbLink})
						}
					}
				}
			}

			if isAudio {
				activity.Type = 2
			}

			if isPaused {
				statePrefix := "Paused"
				if isBuffering {
					statePrefix = "Buffering"
				}

				activity.Details = lineOne
				if isAudio {
					applyMusicActivityText(&activity, *targetItem, cfg.MusicDisplay)
				}
				if *lastRatings != "" {
					activity.State = statePrefix + " | " + *lastRatings
				} else {
					activity.State = statePrefix
				}
				activity.Assets.SmallImage = "https://images.weserv.nl/?url=" + url.QueryEscape(PauseIconURL) + "&w=64&h=64&inv"
				activity.Assets.SmallText = statePrefix
				logInfoAt(1, "Activity", "Sending "+statePrefix+": "+lineOne)
			} else {
				activity.Details = lineOne
				if isAudio {
					applyMusicActivityText(&activity, *targetItem, cfg.MusicDisplay)
					if *lastRatings != "" {
						if activity.State != "" {
							activity.State += " | "
						}
						activity.State += *lastRatings
					}
				} else {
					if *lastRatings != "" {
						activity.State = fmt.Sprintf("%s | %s", lineTwo, *lastRatings)
					} else {
						activity.State = lineTwo
					}
				}
				if startUnix > 0 && endUnix > 0 {
					activity.Timestamps = Timestamps{
						Start: startUnix,
						End:   endUnix,
					}
				}
				logInfoAt(1, "Activity", fmt.Sprintf("Sending: %s - %s", lineOne, lineTwo))
			}

			rpcStarted := time.Now()
			if err := drpc.SetActivity(&activity); err == nil {
				rpcDuration := time.Since(rpcStarted)
				logInfoAt(1, "Discord RPC", "Activity accepted")
				snapshotAge := time.Duration(0)
				if !snapshotReceivedAt.IsZero() {
					snapshotAge = time.Since(snapshotReceivedAt)
				}
				previousActivityGap := time.Since(*lastUpdateTime)
				logInfoAt(4, "Performance", fmt.Sprintf("item=%s source=%s snapshot_to_rpc_ack=%s metadata=%s artwork_search=%s rpc=%s total=%s since_previous_activity=%s", currentID, snapshotSource, snapshotAge.Truncate(time.Millisecond), metadataDuration.Truncate(time.Millisecond), artworkSearchDuration.Truncate(time.Millisecond), rpcDuration.Truncate(time.Millisecond), time.Since(updateStarted).Truncate(time.Millisecond), previousActivityGap.Truncate(time.Millisecond)))
				*lastItemID, *lastPlayState, *lastPosTicks, *lastUpdateTime, *lastBuffering = currentID, isPaused, posTicks, now, isBuffering
				*currentActivity = activity
			} else {
				logWarn("Failed to update Discord activity:", err.Error())
				drpc.Close()
				return true
			}
		}
	} else if currentID == "" && *lastItemID != "" {
		if err := drpc.ClearActivity(); err == nil {
			logInfoAt(1, "Status", "Playback stopped")
			*lastItemID = ""
			*lastPosTicks = 0
			*lastUpdateTime = now
			*lastPoster = ""
			*lastArtworkID = ""
			*currentActivity = Activity{}
			*lastRatings = ""
			*lastTMDBID = 0
			*lastAniListURL = ""
			*lastBuffering = false
		} else {
			logWarn("Failed to clear Discord activity (stopped):", err.Error())
			drpc.Close()
			return true
		}
	} else if currentID == "" && *lastItemID == "" {
		*lastPosTicks = 0
		*lastUpdateTime = now
		*lastPoster = ""
		*lastArtworkID = ""
		*currentActivity = Activity{}
		*lastRatings = ""
		*lastTMDBID = 0
		*lastAniListURL = ""
		*lastBuffering = false
	}
	return false
}

func startCacheCleanup() {
	ticker := time.NewTicker(1 * time.Hour)
	go func() {
		for range ticker.C {
			start := time.Now()

			tmdbSearchCache.Lock()
			for k, v := range tmdbSearchCache.m {
				if time.Since(v.Timestamp) > CacheTTL {
					delete(tmdbSearchCache.m, k)
				}
			}
			tmdbSearchCache.Unlock()

			tmdbEpisodeStillCache.Lock()
			for k, v := range tmdbEpisodeStillCache.m {
				if time.Since(v.Timestamp) > CacheTTL {
					delete(tmdbEpisodeStillCache.m, k)
				}
			}
			tmdbEpisodeStillCache.Unlock()

			anilistSearchCache.Lock()
			for k, v := range anilistSearchCache.m {
				if time.Since(v.Timestamp) > CacheTTL {
					delete(anilistSearchCache.m, k)
				}
			}
			anilistSearchCache.Unlock()

			omdbRatingsCache.Lock()
			for k, v := range omdbRatingsCache.m {
				if time.Since(v.Timestamp) > CacheTTL {
					delete(omdbRatingsCache.m, k)
				}
			}
			omdbRatingsCache.Unlock()

			itunesSearchCache.Lock()
			for k, v := range itunesSearchCache.m {
				if time.Since(v.Timestamp) > CacheTTL {
					delete(itunesSearchCache.m, k)
				}
			}
			itunesSearchCache.Unlock()

			musicbrainzSearchCache.Lock()
			for k, v := range musicbrainzSearchCache.m {
				if time.Since(v.Timestamp) > CacheTTL {
					delete(musicbrainzSearchCache.m, k)
				}
			}
			musicbrainzSearchCache.Unlock()

			lastfmSearchCache.Lock()
			for k, v := range lastfmSearchCache.m {
				if time.Since(v.Timestamp) > CacheTTL {
					delete(lastfmSearchCache.m, k)
				}
			}
			lastfmSearchCache.Unlock()

			jellyfinArtworkCache.Lock()
			for k, v := range jellyfinArtworkCache.m {
				if time.Since(v.Timestamp) > artworkURLCacheTTL(v.Value) {
					delete(jellyfinArtworkCache.m, k)
				}
			}
			jellyfinArtworkCache.Unlock()

			logInfoAt(5, "Cache", fmt.Sprintf("Periodic cleanup completed in %v", time.Since(start).Truncate(time.Microsecond)))
		}
	}()
}

func main() {
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: %s [options]\n\n", filepath.Base(os.Args[0]))
		fmt.Fprintln(flag.CommandLine.Output(), "Options:")
		flag.PrintDefaults()
		fmt.Fprintln(flag.CommandLine.Output(), "\nExamples:")
		fmt.Fprintf(flag.CommandLine.Output(), "  %s\n  %s -config /path/to/config.json\n", filepath.Base(os.Args[0]), filepath.Base(os.Args[0]))
	}

	configPath := flag.String("config", "config.json", "Path to the configuration file")
	disableUpdate := flag.Bool("no-update", false, "Skip the automatic update check")
	infoLevel := flag.Int("info-level", 3, "INFO verbosity from 1 (essential) to 5 (trace)")
	if handled, err := handleUpdateArguments(os.Args); handled {
		if err != nil {
			logError("Update helper failed", err.Error())
			os.Exit(1)
		}
		return
	}
	if args, release := takeUpdateCompletionArgument(os.Args); release != "" {
		os.Args = args
		logInfo("Update", "Done updating to release "+release)
	}
	flag.Parse()
	if *infoLevel < 1 || *infoLevel > 5 {
		logError("Invalid info level", "--info-level must be between 1 and 5")
		os.Exit(2)
	}
	setInfoLogLevel(*infoLevel)

	if !*disableUpdate {
		if updated, err := checkAndInstallUpdate(); err != nil {
			logWarn("Automatic update failed", err.Error())
		} else if updated {
			return
		}
	}

	cfg, err := loadConfig(*configPath)
	if err != nil {
		logError("Config error", err.Error())
		fmt.Fprintf(os.Stderr, "\nTip: edit the generated config file and fill in your Jellyfin URL, token, Discord App ID, and target user before restarting.\n")
		os.Exit(1)
	}

	startCacheCleanup()

	sig := make(chan os.Signal, 1)

	if reloadSig := getReloadSignal(); reloadSig != nil {
		signal.Notify(sig, reloadSig)
	}
	termination := make(chan os.Signal, 1)
	signal.Notify(termination, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(termination)

	reload := make(chan Config, 1)
	go func() {
		for range sig {
			newCfg, err := loadConfig(*configPath)
			if err != nil {
				logWarn("Reload failed", err.Error())
				continue
			}
			logInfoAt(2, "Config reloaded", "")
			reload <- newCfg
		}
	}()

	drpc, err := connectDiscord(cfg.DiscordAppID)
	if err != nil {
		logWarn("Discord not found on startup:", err.Error()+". Will retry in background.")
	} else {
		logInfoAt(1, "Connected to Discord!", "")
	}

	var lastItemID string
	var lastPlayState bool
	var lastPosTicks float64
	var lastBuffering bool
	var lastPoster string
	var lastRatings string
	var lastTMDBID int
	var lastAniListURL string
	var lastArtworkID string
	var currentActivity Activity
	var artworkGeneration uint64
	pendingArtwork := make(map[string]bool)
	artworkResults := make(chan jellyfinArtworkResult, 8)
	lastUpdateTime := time.Now()
	sessionUpdates := make(chan jellyfinSessionSnapshot, 1)
	streamCtx, stopSessionStream := context.WithCancel(context.Background())
	startJellyfinSessionStream(streamCtx, cfg, sessionUpdates)
	defer stopSessionStream()
	fallbackTicker := time.NewTicker(SessionsFallbackInterval)
	defer fallbackTicker.Stop()
	rpcHealthTicker := time.NewTicker(15 * time.Second)
	defer rpcHealthTicker.Stop()

	missingSessionSnapshots := 0

	refreshActivity := func(snapshot jellyfinSessionSnapshot) {
		sessions := snapshot.Sessions
		if drpc == nil || drpc.closed.Load() {
			drpc, err = connectDiscord(cfg.DiscordAppID)
			if err != nil {
				return
			}
			logInfoAt(1, "Late connection to Discord established", "")
			lastItemID = ""
			lastPosTicks = 0
		}

		hasPlayback := hasTargetPlaybackSession(sessions, cfg)
		if !hasPlayback {
			missingSessionSnapshots++
		} else {
			missingSessionSnapshots = 0
		}
		if shouldDeferMissingSessionSnapshot(hasPlayback, lastItemID, missingSessionSnapshots) {
			return
		}

		if updateActivity(drpc, cfg, sessions, snapshot.ReceivedAt, snapshot.Source, &lastItemID, &lastPlayState, &lastPosTicks, &lastUpdateTime, &lastPoster, &lastRatings, &lastTMDBID, &lastAniListURL, &lastBuffering, &lastArtworkID, &currentActivity, artworkResults, pendingArtwork, artworkGeneration) {
			drpc = nil
		}
	}

	fetchSessions := func() {
		sessions, err := getJellyfinSessions(cfg)
		if err != nil {
			logWarn("Jellyfin sessions request failed", err.Error())
			return
		}
		refreshActivity(jellyfinSessionSnapshot{Sessions: sessions, ReceivedAt: time.Now(), Source: "rest"})
	}

	fetchSessions()

	for {
		select {
		case <-termination:
			if drpc != nil {
				drpc.Close()
			}
			return
		case newCfg := <-reload:
			if newCfg.DiscordAppID != cfg.DiscordAppID {
				if drpc != nil {
					drpc.Close()
				}
				drpc, err = connectDiscord(newCfg.DiscordAppID)
				if err != nil {
					logWarn("Discord reconnect failed:", err.Error())
					drpc = nil
				} else {
					logInfoAt(1, "Reconnected to Discord with new App ID", "")
				}
			}
			cfg = newCfg
			stopSessionStream()
			streamCtx, stopSessionStream = context.WithCancel(context.Background())
			startJellyfinSessionStream(streamCtx, cfg, sessionUpdates)
			lastItemID = ""
			lastPlayState = false
			lastPosTicks = 0
			lastBuffering = false
			lastPoster = ""
			lastRatings = ""
			lastTMDBID = 0
			lastAniListURL = ""
			lastArtworkID = ""
			currentActivity = Activity{}
			artworkGeneration++
			logInfoAt(2, "Config applied", "")
			fallbackTicker.Reset(SessionsFallbackInterval)
			fetchSessions()
		case snapshot := <-sessionUpdates:
			refreshActivity(snapshot)
		case result := <-artworkResults:
			delete(pendingArtwork, artworkJobKey(result.Generation, result.ArtworkID))
			logInfoAt(4, "Performance", fmt.Sprintf("artwork_job item=%s duration=%s success=%t", result.ArtworkID, result.Duration.Truncate(time.Millisecond), result.URL != ""))
			if result.Generation != artworkGeneration || result.ArtworkID != lastArtworkID || currentActivity.Name == "" || drpc == nil || result.URL == "" {
				if result.Generation == artworkGeneration && result.ArtworkID == lastArtworkID && lastPoster == pendingArtworkPoster {
					lastPoster = failedArtworkPoster
				}
				continue
			}
			lastPoster = result.URL
			currentActivity.Assets.LargeImage = result.URL
			logInfoAt(3, "Jellyfin Artwork", fmt.Sprintf("Applying uploaded artwork for current item %s", result.ArtworkID))
			rpcStarted := time.Now()
			if err := drpc.SetActivity(&currentActivity); err != nil {
				logWarn("Failed to update Discord artwork:", err.Error())
				drpc.Close()
				drpc = nil
			} else {
				logInfoAt(4, "Performance", fmt.Sprintf("artwork_rpc item=%s duration=%s", result.ArtworkID, time.Since(rpcStarted).Truncate(time.Millisecond)))
			}
		case <-fallbackTicker.C:
			fetchSessions()
		case <-rpcHealthTicker.C:
			if drpc == nil || drpc.closed.Load() {
				drpc, err = connectDiscord(cfg.DiscordAppID)
				if err != nil {
					continue
				}
				logInfoAt(1, "Reconnected to Discord RPC", "")
				lastItemID = ""
				lastPosTicks = 0
				fetchSessions()
			}
		}
	}
}
