// Package gtasks is the personal Google Tasks integration (fork alexdev): a
// one-way projection of the chores assigned to a user into a single Google
// Tasks list named "Donetick". See docs/PROPOSTA-CENTRO-OPERATIVO.md, FASE 4.
//
// This step connects the Google account, keeps its refresh token encrypted
// and shows a dry-run of what would be sent. Nothing is written to Google yet.
package gtasks

import "time"

// Account is the Google account a user connected. RefreshTokenEnc is the
// refresh token sealed with AES-256-GCM (see crypto.go); it never leaves the
// server.
type Account struct {
	UserID          int       `gorm:"column:user_id;primaryKey;autoIncrement:false"`
	GoogleSub       string    `gorm:"column:google_sub;size:255"`
	Email           string    `gorm:"column:email;size:320"`
	RefreshTokenEnc []byte    `gorm:"column:refresh_token_enc"`
	Scopes          string    `gorm:"column:scopes;size:500"`
	Status          string    `gorm:"column:status;size:20"` // connected | error
	ConnectedAt     time.Time `gorm:"column:connected_at"`
	LastError       *string   `gorm:"column:last_error;size:500"`
}

func (Account) TableName() string { return "gtasks_accounts" }

// Settings decides which chores a user sends to Google Tasks.
type Settings struct {
	UserID int `gorm:"column:user_id;primaryKey;autoIncrement:false"`
	// Enabled turns the push on. It cannot be set yet: the push comes in the
	// next step, after the dry-run has been reviewed.
	Enabled          bool      `gorm:"column:enabled;not null;default:false"`
	ProjectIDs       []int     `gorm:"column:project_ids;serializer:json"`            // empty: every project
	IncludeUndated   bool      `gorm:"column:include_undated;not null;default:false"` // zero values must stay false: DefaultSettings gives true
	IncludeRecurring bool      `gorm:"column:include_recurring;not null;default:false"`
	HorizonDays      *int      `gorm:"column:horizon_days"` // nil: no horizon
	NotesExcerpt     bool      `gorm:"column:notes_excerpt;not null;default:false"`
	UpdatedAt        time.Time `gorm:"column:updated_at"`
}

func (Settings) TableName() string { return "gtasks_settings" }

// DefaultSettings is what a user who never saved settings gets.
func DefaultSettings(userID int) Settings {
	return Settings{UserID: userID, IncludeUndated: true, IncludeRecurring: true}
}

// ListName is the one list Donetick creates in the user's Google Tasks.
const ListName = "Donetick"

// Models lists the tables of the integration, for the migration.
func Models() []any { return []any{&Account{}, &Settings{}} }
