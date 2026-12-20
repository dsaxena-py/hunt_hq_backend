package models

import "time"

// Avatar is the user's profile picture: a small JPEG the server re-encoded
// from the upload (so no photo metadata, like location, is kept). It is only
// ever shown to the user. A few KB, so it lives in the database, not the
// bucket.
type Avatar struct {
	ID        uint      `gorm:"primaryKey" json:"-"`
	UserID    uint      `gorm:"not null;uniqueIndex" json:"-"`
	Data      []byte    `gorm:"type:bytea;not null" json:"-"`
	UpdatedAt time.Time `json:"updated_at"`
}
