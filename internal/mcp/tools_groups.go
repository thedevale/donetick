package mcp

// fork alexdev: chore groups. A group only shows chores together; each chore
// keeps its own dates, history, source and completion.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

type groupArguments struct {
	ID        *int    `json:"id"`
	Name      *string `json:"name"`
	ProjectID *int    `json:"projectId"`
	GroupKey  *string `json:"groupKey"`
	Position  *int    `json:"position"`
}

var groupProperties = schema{
	"name":      property("string", "Name of the group, up to 120 characters."),
	"projectId": nullable("integer", "Project the group belongs to (see list_projects). 0 removes it on an update."),
	"groupKey":  property("string", "Stable key integrations use to find the group again, for example anytype:altrove-marketing. Unique in the circle. \"\" removes it on an update."),
	"position":  property("integer", "Order of the group in lists, lowest first."),
}

const groupIDHelp = "Id of the group, as returned by list_chore_groups."

var groupTools = []tool{
	{
		Name:  "list_chore_groups",
		Title: "List chore groups",
		Description: "List the chore groups, with how many of their chores are open and completed. A group shows similar chores as one expandable entry; " +
			"each chore stays independent. A chore's group is its groupId (see list_chores).",
		InputSchema: inputs(nil),
		Annotations: readOnly,
		run:         fixed(http.MethodGet, "/api/v1/chore-groups"),
	},
	{
		Name:        "create_chore_group",
		Title:       "Create chore group",
		Description: "Create a chore group. Put chores in it with move_chores_to_group, or with groupId or groupKey in create_chore and update_chore. Returns the new group.",
		InputSchema: inputs(groupProperties, "name"),
		Annotations: additive,
		run: request(func(arguments json.RawMessage) (apiCall, error) {
			given, err := decodeArguments(arguments, &groupArguments{})
			if err == nil {
				err = requireName(given)
			}
			return apiCall{method: http.MethodPost, path: "/api/v1/chore-groups", body: pick(given, "name", "projectId", "groupKey", "position")}, err
		}),
	},
	{
		Name:        "update_chore_group",
		Title:       "Update chore group",
		Description: "Rename a chore group, or change its project, key or position. Fields that are left out keep their value. Its chores are not touched.",
		InputSchema: inputs(groupProperties.with(schema{"id": property("integer", groupIDHelp)}), "id"),
		Annotations: overwriting,
		run: func(s *session, arguments json.RawMessage) (apiResponse, error) {
			id, given, err := changes(arguments, &groupArguments{}, "name", "projectId", "groupKey", "position")
			if err == nil {
				err = notNull(given, "name", "groupKey", "position")
			}
			if err != nil {
				return apiResponse{}, err
			}
			return s.call(apiCall{method: http.MethodPut, path: fmt.Sprintf("/api/v1/chore-groups/%d", id), body: given})
		},
	},
	{
		Name:        "delete_chore_group",
		Title:       "Delete chore group",
		Description: "Delete a chore group. Its chores are kept as they are, outside any group: nothing is completed, archived or deleted.",
		InputSchema: inputs(schema{"id": property("integer", groupIDHelp)}, "id"),
		Annotations: overwriting,
		run:         byID(http.MethodDelete, "/api/v1/chore-groups/%d"),
	},
	{
		Name:  "move_chores_to_group",
		Title: "Move chores to a group",
		Description: "Put chores in a group, or take them out with groupId 0. Only the group changes: dates, history, source and completion stay. " +
			"Either all the chores move or none does.",
		InputSchema: inputs(schema{
			"choreIds": schema{"type": "array", "minItems": 1, "maxItems": 200, "items": schema{"type": "integer"}, "description": "Ids of the chores to move."},
			"groupId":  property("integer", groupIDHelp+" 0 takes the chores out of their group."),
		}, "choreIds", "groupId"),
		Annotations: overwriting,
		run: request(func(arguments json.RawMessage) (apiCall, error) {
			var args struct {
				ChoreIDs []int `json:"choreIds"`
				GroupID  *int  `json:"groupId"`
			}
			given, err := decodeArguments(arguments, &args)
			if err != nil {
				return apiCall{}, err
			}
			if len(args.ChoreIDs) == 0 || args.GroupID == nil {
				return apiCall{}, errors.New("choreIds and groupId are required")
			}
			return apiCall{method: http.MethodPost, path: "/api/v1/chore-groups/assign", body: pick(given, "choreIds", "groupId")}, nil
		}),
	},
}
