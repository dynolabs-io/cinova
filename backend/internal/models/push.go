package models

import "time"

// PushDevice is one installed app that accepts push notifications.
type PushDevice struct {
	Token           string
	OwnerID         string
	OwnerType       string // Neo4j label: "User" or "Session"
	Platform        string // "ios", "android" or "unknown"
	Country         string // ISO 3166-1 alpha-2
	Streaming       bool   // wants "now streaming" alerts
	Recommendations bool   // wants the weekly recommendation
}

// SavedMovie is a movie on someone's watchlist.
type SavedMovie struct {
	TMDBID  int64
	Title   string
	SavedAt time.Time
}

// StreamingCheck records which subscription services offered a movie in a country.
type StreamingCheck struct {
	TMDBID    int64
	Country   string
	LastSeen  map[int64]time.Time // provider ID → last check that listed it
	CheckedAt time.Time
}

// Kinds of push alert. Each one is a setting on the profile screen.
const (
	AlertStreaming      = "streaming"
	AlertRecommendation = "recommendation"
)

// PushAlert is one thing to tell one device about.
type PushAlert struct {
	ID           int64
	Token        string
	Kind         string
	TMDBID       int64
	Title        string // movie title
	ProviderName string // set for AlertStreaming
	OwnerID      string `db:"-"` // whom it is for; it is dropped if the device has changed hands
}
