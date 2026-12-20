# jellyfin-discord
<h3>Display what you're watching on Jellyfin on Discord.</h3>
Example:
<br>
<img width="363" height="151" alt="image" src="https://github.com/user-attachments/assets/8bd15a56-ad94-4f41-8634-f174446d8796" />
<br>
<h3>Configuration</h3>
Use `config.json` to configure the program. Copy it to a local file before adding tokens or API keys.
<p>An example configuration file could be:
<br>
<img width="531" height="288" alt="image" src="https://github.com/user-attachments/assets/2b12a876-c14b-4263-9061-380f45c3bcd4" />
</p>

<h4>Configuration</h4>
<p>The available values are: jellyfin_url, jellyfin_token, tmdb_api_key, omdb_api_key, discord_app_id, target_user, poll_interval, show_paused, episode_thumbnails, fallback_artwork, generic_item_text, anime_tags, anilist_enabled, enable_buttons, public_jellyfin_url, disable_music, and music_display.</p>

<ul>
  <li><b>poll_interval</b> (seconds): request interval for Jellyfin WebSocket session updates. REST session polling is retained as a one-minute reconciliation fallback.</li>
  <li><b>episode_thumbnails</b> (bool): fetch episode-specific stills from TMDB instead of the series poster</li>
  <li><b>fallback_artwork</b> (bool): prefer Jellyfin artwork or use it when external providers have no image. The bot fetches it with the Jellyfin token and uploads it to AISENSE for Discord to display, with Catbox Litterbox and Uguu as backups. Uploaded artwork is public; AISENSE files expire after 24 hours, Litterbox files after 72 hours, and Uguu files after three hours.</li>
  <li><b>public_jellyfin_url</b> (string): public URL used for the View on Jellyfin button</li>
  <li><b>music_display</b> (string): choose <code>default</code> (track with artist), <code>artist_and_song</code> (artist and track together), or <code>song_only</code>. Defaults to <code>default</code>.</li>
</ul>

<p>Set INFO log verbosity with <code>--info-level=1</code> through <code>--info-level=5</code> (default: <code>3</code>). Level 1 shows essential connection and activity updates; level 2 adds Jellyfin playback details; level 3 adds normal search and artwork logs; level 4 adds performance and provider timing details; level 5 adds cache and low-level artwork diagostics. Warnings and errors are always shown.</p>

<h3>Build</h3>
<pre><code>make test
make build
make build-linux
make build-windows</code></pre>

<h3>Features</h3>
<ul>
  <li><b>Automatic updates</b>: On startup, Linux amd64 and Windows amd64 builds check the latest GitHub release, verify its published SHA-256 digest when available, and restart on the updated version. Use <code>-no-update</code> to skip the check.</li>
  <li><b>Config validation</b>: On startup, required fields (jellyfin_url, jellyfin_token, discord_app_id, target_user) are validated. If any are missing, an error is logged and the program exits.</li>
  <li><b>Playback updates</b>: Jellyfin WebSocket session updates trigger activity refreshes; a REST session request runs at startup and once per minute as a reconciliation fallback.</li>
  <li><b>Auto-reconnect</b>: If Jellyfin becomes unreachable, the WebSocket reconnects automatically and REST reconciliation continues. Configuration reload also reconnects to Discord if the App ID changes.</li>
  <li><b>Music support</b>: Music tracks (type "Audio") are now supported. Discord will show the track name, artist, and album.</li>
  <li><b>Config reload</b>: Send a SIGHUP signal to reload config.json at runtime without restarting. Use: <code>kill -HUP &lt;pid&gt;</code></li>
</ul>
