package model

// fork alexdev: structured metadata of a chore — where it comes from, why it
// is due when it is, the event it is about and the day it is planned for.
// Informational only: none of these fields changes how a chore is completed,
// scheduled or notified.

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxSourceSystem     = 40
	MaxSourceExternalID = 255
	MaxSourceURL        = 2048
	MaxSourceSyncError  = 500
	MaxDueReason        = 500
)

var (
	CompletionModes    = []string{"manual", "source_verified", "bidirectional"}
	SourceSyncStatuses = []string{"ok", "pending", "error", "stale"}
	DueOrigins         = []string{"explicit", "derived", "manual"}

	sourceSystemPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
)

// ChoreMetadata holds the columns. It is embedded in Chore and ChoreDetail;
// the source columns are hidden from JSON and shown as the nested "source"
// object by their MarshalJSON.
type ChoreMetadata struct {
	SourceSystem     *string    `json:"-" gorm:"column:source_system;size:40;uniqueIndex:idx_chores_source,priority:2"`
	SourceExternalID *string    `json:"-" gorm:"column:source_external_id;size:255;uniqueIndex:idx_chores_source,priority:3"`
	SourceURL        *string    `json:"-" gorm:"column:source_url;type:text"`
	CompletionMode   *string    `json:"-" gorm:"column:completion_mode;size:20"`
	SourceSyncStatus *string    `json:"-" gorm:"column:source_sync_status;size:20"`
	SourceSyncedAt   *time.Time `json:"-" gorm:"column:source_synced_at"`
	SourceSyncError  *string    `json:"-" gorm:"column:source_sync_error;size:500"`
	DueOrigin        *string    `json:"dueOrigin" gorm:"column:due_origin;size:10"`  // explicit | derived | manual
	DueReason        *string    `json:"dueReason" gorm:"column:due_reason;size:500"` // why a derived due date is what it is
	EventAt          *time.Time `json:"eventAt" gorm:"column:event_at"`              // the event itself (a live, a meeting), not the due date
	EventAllDay      bool       `json:"eventAllDay" gorm:"column:event_all_day;not null;default:false"`
	PlannedDate      *string    `json:"plannedDate" gorm:"column:planned_date;size:10"` // YYYY-MM-DD: the day the work is planned for
	GroupID          *int       `json:"groupId" gorm:"column:group_id;index"`           // the chore group it is shown in (fork alexdev)
}

// ChoreSource is the API shape of the source columns.
type ChoreSource struct {
	System         string           `json:"system"`
	ExternalID     string           `json:"externalId,omitempty"`
	URL            string           `json:"url,omitempty"`
	CompletionMode string           `json:"completionMode,omitempty"`
	Sync           *ChoreSourceSync `json:"sync,omitempty"`
}

type ChoreSourceSync struct {
	Status string     `json:"status,omitempty"`
	At     *time.Time `json:"at,omitempty"`
	Error  string     `json:"error,omitempty"`
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// Source returns the source block, or nil when the chore has no source.
func (m ChoreMetadata) Source() *ChoreSource {
	if deref(m.SourceSystem) == "" {
		return nil
	}
	source := &ChoreSource{
		System:         *m.SourceSystem,
		ExternalID:     deref(m.SourceExternalID),
		URL:            deref(m.SourceURL),
		CompletionMode: deref(m.CompletionMode),
	}
	if deref(m.SourceSyncStatus) != "" || m.SourceSyncedAt != nil || deref(m.SourceSyncError) != "" {
		source.Sync = &ChoreSourceSync{
			Status: deref(m.SourceSyncStatus),
			At:     m.SourceSyncedAt,
			Error:  deref(m.SourceSyncError),
		}
	}
	return source
}

// SetSource writes a source block back into the columns (nil clears it).
func (m *ChoreMetadata) SetSource(source *ChoreSource) {
	m.SourceSystem, m.SourceExternalID, m.SourceURL, m.CompletionMode = nil, nil, nil, nil
	m.SourceSyncStatus, m.SourceSyncedAt, m.SourceSyncError = nil, nil, nil
	if source == nil || source.System == "" {
		return
	}
	m.SourceSystem = optional(source.System)
	m.SourceExternalID = optional(source.ExternalID)
	m.SourceURL = optional(source.URL)
	m.CompletionMode = optional(source.CompletionMode)
	if source.Sync != nil {
		m.SourceSyncStatus = optional(source.Sync.Status)
		m.SourceSyncedAt = source.Sync.At
		m.SourceSyncError = optional(source.Sync.Error)
	}
}

func optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// ChoreMetadataPatch is the request side, shared by REST, the lite API and
// MCP. A field that is absent or null keeps the stored value; an empty string
// clears it. source.system "" removes the whole source block.
type ChoreMetadataPatch struct {
	Source      *ChoreSourcePatch `json:"source"`
	DueOrigin   *string           `json:"dueOrigin"`
	DueReason   *string           `json:"dueReason"`
	EventAt     *string           `json:"eventAt"` // RFC 3339; "" clears
	EventAllDay *bool             `json:"eventAllDay"`
	PlannedDate *string           `json:"plannedDate"` // YYYY-MM-DD; "" clears
	// Group: groupId 0 takes the chore out of its group. groupKey finds the
	// group with that stable key, creating it (named groupName, or the key)
	// when missing; "" takes the chore out. Resolved by the handler.
	GroupID   *int    `json:"groupId"`
	GroupKey  *string `json:"groupKey"`
	GroupName *string `json:"groupName"`
}

type ChoreSourcePatch struct {
	System         *string               `json:"system"`
	ExternalID     *string               `json:"externalId"`
	URL            *string               `json:"url"`
	CompletionMode *string               `json:"completionMode"`
	Sync           *ChoreSourceSyncPatch `json:"sync"`
}

type ChoreSourceSyncPatch struct {
	Status *string `json:"status"`
	At     *string `json:"at"` // RFC 3339; set to now when only the status is sent
	Error  *string `json:"error"`
}

// IsEmpty reports whether the patch changes nothing.
func (p ChoreMetadataPatch) IsEmpty() bool {
	return p.Source == nil && p.DueOrigin == nil && p.DueReason == nil &&
		p.EventAt == nil && p.EventAllDay == nil && p.PlannedDate == nil &&
		p.GroupID == nil && p.GroupKey == nil && p.GroupName == nil
}

func oneOf(value string, allowed []string) bool {
	for _, item := range allowed {
		if value == item {
			return true
		}
	}
	return false
}

func checkText(field, value string, max int) error {
	if utf8.RuneCountInString(value) > max {
		return fmt.Errorf("%s can be at most %d characters", field, max)
	}
	if hasControl(value, false) {
		return fmt.Errorf("%s cannot contain control characters", field)
	}
	return nil
}

func applyText(target **string, patch *string) {
	if patch == nil {
		return
	}
	*target = optional(strings.TrimSpace(*patch))
}

func parseTimestamp(field, value string) (*time.Time, error) {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, fmt.Errorf("%s must be an RFC 3339 timestamp, e.g. 2026-12-16T20:30:00+01:00", field)
	}
	utc := parsed.UTC()
	return &utc, nil
}

// Apply returns current with the patch applied and validated.
func (p ChoreMetadataPatch) Apply(current ChoreMetadata, now time.Time) (ChoreMetadata, error) {
	next := current

	if p.Source != nil {
		source := *p.Source
		if source.System != nil {
			system := strings.ToLower(strings.TrimSpace(*source.System))
			source.System = &system
		}
		applyText(&next.SourceSystem, source.System)
		applyText(&next.SourceExternalID, source.ExternalID)
		applyText(&next.SourceURL, source.URL)
		applyText(&next.CompletionMode, source.CompletionMode)
		if sync := source.Sync; sync != nil {
			applyText(&next.SourceSyncStatus, sync.Status)
			applyText(&next.SourceSyncError, sync.Error)
			switch {
			case sync.At != nil && strings.TrimSpace(*sync.At) == "":
				next.SourceSyncedAt = nil
			case sync.At != nil:
				at, err := parseTimestamp("source.sync.at", strings.TrimSpace(*sync.At))
				if err != nil {
					return current, err
				}
				next.SourceSyncedAt = at
			case sync.Status != nil && deref(next.SourceSyncStatus) != "":
				at := now.UTC()
				next.SourceSyncedAt = &at
			}
			if sync.Status != nil && deref(next.SourceSyncStatus) == "" {
				// No status, no sync: the time and the error go with it.
				next.SourceSyncedAt, next.SourceSyncError = nil, nil
			}
		}
		if source.System != nil && *source.System == "" {
			if deref(source.ExternalID) != "" || deref(source.URL) != "" || deref(source.CompletionMode) != "" {
				return current, errors.New("source.system is required with the other source fields")
			}
			next.SetSource(nil)
		}
	}

	applyText(&next.DueOrigin, p.DueOrigin)
	applyText(&next.DueReason, p.DueReason)
	if p.EventAt != nil {
		if value := strings.TrimSpace(*p.EventAt); value == "" {
			next.EventAt = nil
		} else {
			at, err := parseTimestamp("eventAt", value)
			if err != nil {
				return current, err
			}
			next.EventAt = at
		}
	}
	if p.EventAllDay != nil {
		next.EventAllDay = *p.EventAllDay
	}
	applyText(&next.PlannedDate, p.PlannedDate)
	if p.GroupID != nil {
		if *p.GroupID < 0 {
			return current, errors.New("groupId must be a group id, or 0 to take the chore out of its group")
		}
		if *p.GroupID == 0 {
			next.GroupID = nil
		} else {
			id := *p.GroupID
			next.GroupID = &id
		}
	}

	if err := next.Validate(); err != nil {
		return current, err
	}
	return next, nil
}

// Validate checks every stored value, so it can run on the merged result.
func (m ChoreMetadata) Validate() error {
	system := deref(m.SourceSystem)
	if system == "" {
		if deref(m.SourceExternalID) != "" || deref(m.SourceURL) != "" || deref(m.CompletionMode) != "" ||
			deref(m.SourceSyncStatus) != "" || deref(m.SourceSyncError) != "" || m.SourceSyncedAt != nil {
			return errors.New("source.system is required with the other source fields")
		}
	} else {
		if len(system) > MaxSourceSystem || !sourceSystemPattern.MatchString(system) {
			return fmt.Errorf("source.system must be lowercase letters, digits, '.', '_' or '-', at most %d characters", MaxSourceSystem)
		}
	}
	if err := checkText("source.externalId", deref(m.SourceExternalID), MaxSourceExternalID); err != nil {
		return err
	}
	if url := deref(m.SourceURL); url != "" {
		if len(url) > MaxSourceURL {
			return fmt.Errorf("source.url can be at most %d characters", MaxSourceURL)
		}
		if err := ValidateActionURL(url); err != nil {
			return fmt.Errorf("source.url: %w", err)
		}
	}
	if mode := deref(m.CompletionMode); mode != "" && !oneOf(mode, CompletionModes) {
		return fmt.Errorf("source.completionMode must be one of %s", strings.Join(CompletionModes, ", "))
	}
	if status := deref(m.SourceSyncStatus); status != "" && !oneOf(status, SourceSyncStatuses) {
		return fmt.Errorf("source.sync.status must be one of %s", strings.Join(SourceSyncStatuses, ", "))
	}
	if err := checkText("source.sync.error", deref(m.SourceSyncError), MaxSourceSyncError); err != nil {
		return err
	}
	if origin := deref(m.DueOrigin); origin != "" && !oneOf(origin, DueOrigins) {
		return fmt.Errorf("dueOrigin must be one of %s", strings.Join(DueOrigins, ", "))
	}
	if reason := deref(m.DueReason); reason != "" {
		if utf8.RuneCountInString(reason) > MaxDueReason {
			return fmt.Errorf("dueReason can be at most %d characters", MaxDueReason)
		}
	}
	if day := deref(m.PlannedDate); day != "" {
		if _, err := time.Parse("2006-01-02", day); err != nil {
			return errors.New("plannedDate must be a date in the form YYYY-MM-DD")
		}
	}
	return nil
}

// MarshalJSON adds the nested "source" object to a chore.
func (c Chore) MarshalJSON() ([]byte, error) {
	type fields Chore
	return json.Marshal(struct {
		fields
		Source   *ChoreSource `json:"source"`
		Waiting  *Waiting     `json:"waiting"`
		Outcomes []Outcome    `json:"outcomes,omitempty"`
	}{fields(c), c.ChoreMetadata.Source(), c.Waiting(), c.Outcomes()})
}

// UnmarshalJSON reads the nested "source" object back into the columns.
func (c *Chore) UnmarshalJSON(data []byte) error {
	type fields Chore
	var decoded struct {
		*fields
		Source   *ChoreSource `json:"source"`
		Waiting  *Waiting     `json:"waiting"`
		Outcomes []Outcome    `json:"outcomes,omitempty"`
	}
	decoded.fields = (*fields)(c)
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	c.ChoreMetadata.SetSource(decoded.Source)
	if decoded.Waiting != nil {
		c.NotificationMetadataV2 = c.NotificationMetadataV2.WithWaiting(decoded.Waiting)
	}
	if len(decoded.Outcomes) > 0 {
		c.NotificationMetadataV2 = c.NotificationMetadataV2.WithOutcomes(decoded.Outcomes)
	}
	return nil
}

// MarshalJSON adds the nested "source" object to the chore details.
func (c ChoreDetail) MarshalJSON() ([]byte, error) {
	type fields ChoreDetail
	return json.Marshal(struct {
		fields
		Source   *ChoreSource `json:"source"`
		Waiting  *Waiting     `json:"waiting"`
		Outcomes []Outcome    `json:"outcomes,omitempty"`
	}{fields(c), c.ChoreMetadata.Source(), c.NotificationMetaV2.waiting(), c.NotificationMetaV2.outcomes()})
}

// Columns maps the metadata to its database columns, for partial updates.
func (m ChoreMetadata) Columns() map[string]interface{} {
	return map[string]interface{}{
		"source_system":      m.SourceSystem,
		"source_external_id": m.SourceExternalID,
		"source_url":         m.SourceURL,
		"completion_mode":    m.CompletionMode,
		"source_sync_status": m.SourceSyncStatus,
		"source_synced_at":   m.SourceSyncedAt,
		"source_sync_error":  m.SourceSyncError,
		"due_origin":         m.DueOrigin,
		"due_reason":         m.DueReason,
		"event_at":           m.EventAt,
		"event_all_day":      m.EventAllDay,
		"planned_date":       m.PlannedDate,
		"group_id":           m.GroupID,
	}
}
