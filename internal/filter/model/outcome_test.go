package model

import (
	"testing"

	"github.com/gin-gonic/gin/binding"
)

// fork alexdev: the conditions the fork adds can be saved, unknown ones cannot.
func TestForkConditionsCanBeSaved(t *testing.T) {
	for kind, accepted := range map[string]bool{"workType": true, "outcome": true, "something": false} {
		err := binding.Validator.ValidateStruct(FilterReq{Name: "To read", Conditions: FilterConditions{{Type: kind, Operator: "is", Value: []string{"ready"}}}})
		if (err == nil) != accepted {
			t.Errorf("%s: accepted %v, error %v", kind, accepted, err)
		}
	}
}
