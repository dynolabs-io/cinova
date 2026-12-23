package models

import "time"

// UserRecord is one thing the graph knows about an owner: the profile, or what they did
// with one title.
type UserRecord struct {
	OwnerType string // "User" or "Session"
	OwnerID   string
	Kind      string // "PROFILE", "RATED", "SAVED" or "DISMISSED"
	MediaType string // "movie" or "tv", empty for a profile
	TMDBID    int64  // 0 for a profile
	Props     map[string]interface{}
}

// TitleRef names a title. A movie and a TV show can have the same TMDB ID.
type TitleRef struct {
	MediaType string
	TMDBID    int64
}

// UserCopy is one dated copy of all user records.
type UserCopy struct {
	TakenAt time.Time
	Records int
}
