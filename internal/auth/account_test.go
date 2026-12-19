package auth

import (
	"reflect"
	"testing"

	"github.com/dsaxena-py/hunt_hq_backend/internal/models"
)

// Every model with a user_id must be deleted with the account.
func TestUserTablesCoverModels(t *testing.T) {
	covered := map[reflect.Type]bool{}
	for _, m := range userTables() {
		covered[reflect.TypeOf(m).Elem()] = true
	}
	for _, m := range models.All() {
		typ := reflect.TypeOf(m).Elem()
		if _, ok := typ.FieldByName("UserID"); ok && !covered[typ] {
			t.Errorf("%s has a UserID but isn't deleted with the account; add it to userTables", typ.Name())
		}
	}
}
