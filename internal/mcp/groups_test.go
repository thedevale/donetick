package mcp

import (
	"testing"

	chModel "donetick.com/core/internal/chore/model"
	"github.com/stretchr/testify/require"
)

// fork alexdev: chore groups gather chores without changing them. Each chore
// keeps its dates, history and completion; an update that does not name the
// group keeps it; deleting a group keeps its chores.
func TestChoreGroups(t *testing.T) {
	engine, db := newServer(t)
	type withID struct {
		ID int `json:"id"`
	}
	project := mustCall[withID](t, engine, alexToken, "create_project", map[string]any{"name": "Altrove"}).ID

	type groupCounts struct {
		ID        int     `json:"id"`
		Name      string  `json:"name"`
		ProjectID *int    `json:"projectId"`
		GroupKey  *string `json:"groupKey"`
		Open      int     `json:"open"`
		Completed int     `json:"completed"`
	}
	groups := func(t *testing.T) map[string]groupCounts {
		t.Helper()
		listed := mustCall[[]groupCounts](t, engine, alexToken, "list_chore_groups", map[string]any{})
		byName := map[string]groupCounts{}
		for _, g := range listed {
			byName[g.Name] = g
		}
		return byName
	}
	group := func(t *testing.T, id int) *int {
		t.Helper()
		return storedChore(t, db, id).GroupID
	}

	// An integration sends a groupKey: the group is made once, in the chore's project.
	first := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{
		"name": "Pubblicare il post 13", "dueDate": "2026-12-29", "plannedDate": "2026-12-18", "projectId": project,
		"groupKey": "anytype:altrove-marketing", "groupName": "Pubblicazioni marketing Altrove",
	})
	second := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{
		"name": "Pubblicare il post 10", "dueDate": "2027-01-05", "plannedDate": "2026-12-18", "projectId": project,
		"groupKey": "anytype:altrove-marketing",
	})
	loose := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Fuori dal gruppo", "dueDate": "2027-01-10"})

	altrove := groups(t)["Pubblicazioni marketing Altrove"]
	require.NotZero(t, altrove.ID)
	require.Equal(t, project, *altrove.ProjectID)
	require.Equal(t, "anytype:altrove-marketing", *altrove.GroupKey)
	require.Len(t, groups(t), 1, "the second chore reuses the group of the key")
	require.Equal(t, altrove.ID, *group(t, first))
	require.Equal(t, altrove.ID, *group(t, second))
	require.Nil(t, group(t, loose))
	require.Equal(t, 2, altrove.Open)

	t.Run("an update that does not name the group keeps it, and the dates", func(t *testing.T) {
		before := storedChore(t, db, first)
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": first, "name": "Pubblicare il post 13 «One World»", "priority": 2})
		after := storedChore(t, db, first)
		require.Equal(t, altrove.ID, *after.GroupID)
		require.Equal(t, "2026-12-18", *after.PlannedDate)
		require.True(t, before.NextDueDate.Equal(*after.NextDueDate))
	})

	t.Run("completing one chore leaves the others open", func(t *testing.T) {
		mustSucceed(t, engine, alexToken, "complete_chore", map[string]any{"id": second})
		require.True(t, storedChore(t, db, first).IsActive)
		require.False(t, storedChore(t, db, second).IsActive)
		g := groups(t)["Pubblicazioni marketing Altrove"]
		require.Equal(t, 1, g.Open)
		require.Equal(t, 1, g.Completed)
		require.Equal(t, altrove.ID, *group(t, second), "a completed chore stays in its group")
	})

	t.Run("move in and out without touching anything else", func(t *testing.T) {
		before := storedChore(t, db, loose)
		mustSucceed(t, engine, alexToken, "move_chores_to_group", map[string]any{"choreIds": []int{loose}, "groupId": altrove.ID})
		after := storedChore(t, db, loose)
		require.Equal(t, altrove.ID, *after.GroupID)
		require.True(t, after.IsActive)
		require.True(t, before.NextDueDate.Equal(*after.NextDueDate))
		require.Greater(t, after.SyncVersion, before.SyncVersion, "clients see the change")
		mustSucceed(t, engine, alexToken, "move_chores_to_group", map[string]any{"choreIds": []int{loose}, "groupId": 0})
		require.Nil(t, group(t, loose))
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": loose, "groupId": altrove.ID})
		require.Equal(t, altrove.ID, *group(t, loose))
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": loose, "groupId": 0})
		require.Nil(t, group(t, loose))
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": loose, "groupKey": "anytype:altrove-marketing"})
		require.Equal(t, altrove.ID, *group(t, loose))
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": loose, "groupKey": ""})
		require.Nil(t, group(t, loose))
	})

	t.Run("wrong groups are refused and nothing moves", func(t *testing.T) {
		require.Contains(t, mustFail(t, engine, alexToken, "update_chore", map[string]any{"id": loose, "groupId": 999}), "not a group of this circle")
		require.Contains(t, mustFail(t, engine, alexToken, "move_chores_to_group", map[string]any{"choreIds": []int{loose, 999}, "groupId": altrove.ID}), "Nothing moved")
		require.Nil(t, group(t, loose))
		require.Contains(t, mustFail(t, engine, alexToken, "create_chore_group", map[string]any{"name": "Doppio", "groupKey": "anytype:altrove-marketing"}), "already has this groupKey")
	})

	t.Run("manual groups, rename and delete keep the chores", func(t *testing.T) {
		manual := mustCall[withID](t, engine, alexToken, "create_chore_group", map[string]any{"name": "Varie"}).ID
		mustSucceed(t, engine, alexToken, "move_chores_to_group", map[string]any{"choreIds": []int{loose}, "groupId": manual})
		mustSucceed(t, engine, alexToken, "update_chore_group", map[string]any{"id": manual, "name": "Varie casa"})
		require.Contains(t, groups(t), "Varie casa")
		var histories int64
		require.NoError(t, db.Model(&chModel.ChoreHistory{}).Where("chore_id = ?", second).Count(&histories).Error)
		mustSucceed(t, engine, alexToken, "delete_chore_group", map[string]any{"id": altrove.ID})
		mustSucceed(t, engine, alexToken, "delete_chore_group", map[string]any{"id": manual})
		require.Empty(t, groups(t))
		for _, id := range []int{first, second, loose} {
			require.Nil(t, group(t, id))
		}
		require.True(t, storedChore(t, db, first).IsActive)
		require.True(t, storedChore(t, db, loose).IsActive)
		var after int64
		require.NoError(t, db.Model(&chModel.ChoreHistory{}).Where("chore_id = ?", second).Count(&after).Error)
		require.Equal(t, histories, after, "the history is kept")
	})

	t.Run("saved filters accept plannedDate", func(t *testing.T) {
		mustSucceed(t, engine, alexToken, "create_filter", map[string]any{
			"name": "Pianificate oggi", "conditions": []map[string]any{{"type": "plannedDate", "operator": "isDueToday"}},
		})
	})
}
