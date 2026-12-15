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
	// Push bookkeeping, shown in the settings.
	LastSyncAt  *time.Time `gorm:"column:last_sync_at"` // last round that ended without errors
	SyncedCount int        `gorm:"column:synced_count;not null;default:0"`
	LastPushMs  *int64     `gorm:"column:last_push_ms"` // last change: Donetick write -> Google answer
}

func (Account) TableName() string { return "gtasks_accounts" }

// Settings decides which chores a user sends to Google Tasks.
type Settings struct {
	UserID int `gorm:"column:user_id;primaryKey;autoIncrement:false"`
	// Enabled turns the push on; it needs a connected account.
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

// Account states.
const (
	StatusConnected = "connected"
	StatusReconnect = "needs_reconnect" // Google refused the token: connect again
)

// List is the Google list Donetick created for a user.
type List struct {
	UserID       int        `gorm:"column:user_id;primaryKey;autoIncrement:false"`
	GoogleListID string     `gorm:"column:google_list_id;size:255"`
	CreatedAt    time.Time  `gorm:"column:created_at"`
	PulledAt     *time.Time `gorm:"column:pulled_at"` // last read of the changes on Google
}

func (List) TableName() string { return "gtasks_lists" }

// Link states.
const (
	LinkOpen          = "open"
	LinkCompleted     = "completed"
	LinkRemoteDeleted = "remote_deleted" // deleted on Google: not created again for that occurrence
)

// Link ties one occurrence of a chore to the Google task written for it.
type Link struct {
	ID            int       `gorm:"column:id;primaryKey"`
	UserID        int       `gorm:"column:user_id;not null;uniqueIndex:idx_gtasks_link_occurrence,priority:1;uniqueIndex:idx_gtasks_link_task,priority:1"`
	ChoreID       int       `gorm:"column:chore_id;not null;uniqueIndex:idx_gtasks_link_occurrence,priority:2"`
	OccurrenceKey string    `gorm:"column:occurrence_key;size:40;not null;uniqueIndex:idx_gtasks_link_occurrence,priority:3"`
	GoogleListID  string    `gorm:"column:google_list_id;size:255"`
	GoogleTaskID  string    `gorm:"column:google_task_id;size:255;not null;uniqueIndex:idx_gtasks_link_task,priority:2"`
	PushedHash    string    `gorm:"column:pushed_hash;size:64"`
	PushedUpdated string    `gorm:"column:pushed_updated;size:40"` // Google's updated stamp after our write
	State         string    `gorm:"column:state;size:20;not null"`
	HistoryMark   int       `gorm:"column:history_mark;not null;default:0"` // last chore history id seen when linked
	CreatedAt     time.Time `gorm:"column:created_at"`
	UpdatedAt     time.Time `gorm:"column:updated_at"`
}

func (Link) TableName() string { return "gtasks_links" }

// ListName is the one list Donetick creates in the user's Google Tasks.
const ListName = "Donetick"

// Models lists the tables of the integration, for the migration.
func Models() []any { return []any{&Account{}, &Settings{}, &List{}, &Link{}} }
