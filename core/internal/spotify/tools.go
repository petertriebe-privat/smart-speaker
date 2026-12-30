package spotify

import (
	"echo-assistant/internal/prompts"
	"echo-assistant/internal/tools"
)

// accountProperty is the same "account" argument of every tool.
const accountProperty = `"account": {"type": "string", "description": "whose Spotify: a person's name, '' = the person talking (else the admin's)"}`

// AddTools registers play_music, music_control, music_speakers, music_playlist, music_library
// and music_insights (nothing if Spotify is not configured). All are slow (TLS to Spotify, a
// few hundred ms per request); every call already runs in its own goroutine. The tools pick
// the account themselves (the person talking, else the admin's), so none is Private.
func (s *Service) AddTools(r *tools.Registry) {
	if !s.Configured() {
		return
	}
	r.Add(tools.Tool{
		Name: "play_music",
		Description: "Plays music, podcasts or audiobooks from Spotify on any speaker at home or a phone. Without a named " +
			"place it plays here. For a mood, an occasion or 'something like X' put a list together yourself " +
			"(type tracks, from your own music knowledge; music_insights shows the user's taste). Not for radio " +
			"stations and Spotify's own mixes (Mix der Woche, Daily Mix, Release Radar): those are alexa on an " +
			"Echo. Pause, skip and volume: music_control; moving to another speaker: music_speakers.",
		Parameters: `{"type": "object", "additionalProperties": false,
            "properties": {"what": {"type": "string", "description": "search words or playlist name, e.g. 'Daft Punk Get Lucky'; '' for liked/top/tracks"},
                           "type": {"type": "string", "enum": ["track", "album", "artist", "playlist", "my_playlist", "liked", "top", "show", "episode", "audiobook", "tracks"], "description": "playlist: a search; my_playlist: an own or followed one by name; liked: the liked songs; top: the user's most played songs (period); show: a podcast; tracks: your own list"},
                           "tracks": {"type": "array", "items": {"type": "string"}, "description": "type tracks: up to 15, 'Artist - Title' each"},
                           "speaker": {"type": "string", "description": "e.g. 'Echo Wohnzimmer', 'Küche', 'Handy'; '' = the assistant's own speaker (the default; a room only when the user names one)"},
                           "shuffle": {"type": "boolean"},
                           "queue": {"type": "boolean", "description": "true: after what plays now instead of right away"},
                           "volume": {"type": "integer", "minimum": 0, "maximum": 100, "description": "set before it starts, e.g. quiet for waking up"},
                           "period": {"type": "string", "enum": ["4_weeks", "6_months", "all_time"], "description": "type top"},
                           ` + accountProperty + `},
            "required": ["what", "type", "speaker"]}`,
		Channels: tools.Everywhere,
		Run:      s.playMusic,
	})
	r.Add(tools.Tool{
		Name: "music_control",
		Description: "Controls what Spotify plays now: pause, resume, next, previous, seek, volume, shuffle, repeat; " +
			"status says what plays where (with a link to share), queue what comes next. While Spotify plays, " +
			"these go here, not to alexa. Starting music is play_music. A sleep timer is create_task with the " +
			"instruction to pause.",
		Parameters: `{"type": "object", "additionalProperties": false,
            "properties": {"action": {"type": "string", "enum": ["status", "pause", "resume", "next", "previous", "seek", "volume", "shuffle", "repeat", "queue"]},
                           "seconds": {"type": "integer", "description": "seek: relative, e.g. -30"},
                           "level": {"type": "integer", "minimum": 0, "maximum": 100, "description": "volume: absolute; or step"},
                           "step": {"type": "integer", "minimum": -100, "maximum": 100, "description": "volume: relative, e.g. -10"},
                           "on": {"type": "boolean", "description": "shuffle"},
                           "mode": {"type": "string", "enum": ["off", "track", "context"], "description": "repeat"},
                           "speaker": {"type": "string", "description": "only to control a certain one, '' = the one playing"},
                           ` + accountProperty + `},
            "required": ["action"]}`,
		Channels: tools.Everywhere,
		Run:      s.musicControl,
	})
	r.Add(tools.Tool{
		Name: "music_speakers",
		Description: "Spotify's speakers: list (all devices Spotify sees, which one plays, volumes), move (the music continues on " +
			"another speaker, also an Echo: 'mach die Musik in der Küche an', 'spiel auf dem Echo im Arbeitszimmer weiter', " +
			"'hol die Musik zu dir zurück' = speaker '" + prompts.Name() + "'; not alexa), volume (of one speaker).",
		Parameters: `{"type": "object", "additionalProperties": false,
            "properties": {"action": {"type": "string", "enum": ["list", "move", "volume"]},
                           "speaker": {"type": "string"},
                           "level": {"type": "integer", "minimum": 0, "maximum": 100},
                           ` + accountProperty + `},
            "required": ["action"]}`,
		Channels: tools.Everywhere,
		Run:      s.musicSpeakers,
	})
	r.Add(tools.Tool{
		Name: "music_playlist",
		Description: "Manages the user's Spotify playlists: list (own and followed), show (songs of an own playlist), create (name, " +
			"optional description and tracks), add / remove tracks ('Artist - Title' or 'current' = the song playing now), " +
			"rename (new name and/or description), delete (after the user confirmed). Only own playlists can be changed " +
			"or read; followed ones can be played.",
		Parameters: `{"type": "object", "additionalProperties": false,
            "properties": {"action": {"type": "string", "enum": ["list", "show", "create", "add", "remove", "rename", "delete"]},
                           "playlist": {"type": "string", "description": "name of an existing playlist"},
                           "name": {"type": "string", "description": "create: its name; rename: the new name"},
                           "description": {"type": "string"},
                           "public": {"type": "boolean", "description": "default private"},
                           "tracks": {"type": "array", "items": {"type": "string"}, "description": "'Artist - Title' or 'current'"},
                           ` + accountProperty + `},
            "required": ["action"]}`,
		Channels: tools.Everywhere,
		Run:      s.musicPlaylist,
	})
	r.Add(tools.Tool{
		Name: "music_library",
		Description: "The user's Spotify library: like / unlike (save or remove a song, album, podcast, episode, audiobook, follow " +
			"an artist or playlist; what 'current' = the song playing now), check (is it saved?), list (saved items of a " +
			"type, newest first).",
		Parameters: `{"type": "object", "additionalProperties": false,
            "properties": {"action": {"type": "string", "enum": ["like", "unlike", "check", "list"]},
                           "type": {"type": "string", "enum": ["track", "album", "artist", "playlist", "show", "episode", "audiobook"]},
                           "what": {"type": "string", "description": "search words or 'current'"},
                           ` + accountProperty + `},
            "required": ["action", "type"]}`,
		Channels: tools.Everywhere,
		Run:      s.musicLibrary,
	})
	r.Add(tools.Tool{
		Name: "music_insights",
		Description: "What the user listens to and catalog facts: top_tracks / top_artists (period), recent (what played lately, " +
			"'what was that song earlier?'), artist_albums (an artist's albums and singles with years), album_tracks, " +
			"show_episodes (a podcast's newest episodes, whether heard). Spotify gives no genres, popularity or similar " +
			"artists any more: use your own knowledge for those.",
		Parameters: `{"type": "object", "additionalProperties": false,
            "properties": {"action": {"type": "string", "enum": ["top_tracks", "top_artists", "recent", "artist_albums", "album_tracks", "show_episodes"]},
                           "period": {"type": "string", "enum": ["4_weeks", "6_months", "all_time"]},
                           "what": {"type": "string", "description": "artist, album or podcast name"},
                           ` + accountProperty + `},
            "required": ["action"]}`,
		Channels: tools.Everywhere,
		Run:      s.musicInsights,
	})
}
