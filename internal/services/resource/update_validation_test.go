package resource

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"rmbl/internal/database"
	"rmbl/internal/models"
)

// A resource whose stored name predates the current rule can still be edited
// as long as the name and type stay the same.
func TestUpdateResource_LegacyNameStaysEditable(t *testing.T) {
	e := newUpdateEnv(t, "upd-legacy")
	res := e.create(t, "upd-legacy-res", e.outsider.ID, nil)
	require.NoError(t, database.DB.Model(&models.NomadResource{}).Where("id = ?", res.ID).Update("name", "Legacy Name").Error)
	res.Name = "Legacy Name"

	in := updateInput(res, "")
	in.Description = "changed"
	_, err := e.svc.UpdateResource(res.ID, in, e.outsider.ID)
	require.NoError(t, err)
	assert.Equal(t, "changed", reload(t, res.ID).Description)

	in.Name = "Other Name"
	_, err = e.svc.UpdateResource(res.ID, in, e.outsider.ID)
	assert.ErrorIs(t, err, ErrInvalidName)
}

func TestUpdateResource_ValidatesNameAndType(t *testing.T) {
	e := newUpdateEnv(t, "upd-val")
	res := e.create(t, "upd-val-res", e.outsider.ID, nil)
	e.create(t, "Upd-Val-Taken", e.outsider.ID, nil)

	tests := []struct {
		name string
		mod  func(*UpdateInput)
		want error
	}{
		{"bad name", func(in *UpdateInput) { in.Name = "a/b" }, ErrInvalidName},
		{"empty name", func(in *UpdateInput) { in.Name = "" }, ErrInvalidName},
		{"bad type", func(in *UpdateInput) { in.Type = "widget" }, ErrInvalidType},
		{"duplicate in another case", func(in *UpdateInput) { in.Name = "upd-val-taken" }, ErrDuplicateName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := updateInput(res, "")
			tt.mod(&in)
			_, err := e.svc.UpdateResource(res.ID, in, e.outsider.ID)
			assert.ErrorIs(t, err, tt.want)
			assert.True(t, IsInputError(err))
			assert.Equal(t, "upd-val-res", reload(t, res.ID).Name)
		})
	}
}

func TestUpdateResource_RenameOntoSoftDeletedName(t *testing.T) {
	e := newUpdateEnv(t, "upd-sd")
	// Organisation namespace: its unique index covers soft-deleted rows.
	old := e.create(t, "upd-sd-held", e.ownerA.ID, &e.orgA.ID)
	require.NoError(t, e.svc.DeleteResource(old.ID, e.ownerA.ID))
	res := e.create(t, "upd-sd-res", e.ownerA.ID, &e.orgA.ID)

	in := updateInput(res, "")
	in.Name = "upd-sd-held"
	_, err := e.svc.UpdateResource(res.ID, in, e.ownerA.ID)
	require.NoError(t, err)
	assert.Equal(t, "upd-sd-held", reload(t, res.ID).Name)
}
