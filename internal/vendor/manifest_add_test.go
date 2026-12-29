package vendor

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// The merge keeps every entry of every list. The structs are filled by
// reflection, so a field added to Manifest and left out of the merge fails
// here: a new list comes out short of its old entry, and a field of a new type
// stops the test until it is taught one.
func TestManifestAddKeepsEveryField(t *testing.T) {
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var old, planned, want Manifest
	ov, pv, wv := reflect.ValueOf(&old).Elem(), reflect.ValueOf(&planned).Elem(), reflect.ValueOf(&want).Elem()
	for i := range ov.NumField() {
		name := ov.Type().Field(i).Name
		var o, p, w any
		switch ov.Field(i).Interface().(type) {
		case []string:
			o, p, w = []string{"a-" + name}, []string{"b-" + name}, []string{"a-" + name, "b-" + name}
		case []VendoredIdentity:
			o = []VendoredIdentity{{Handle: "a", Ext: []string{"a.yaml"}}, {Handle: "c", Ext: []string{"a.yaml"}}}
			p = []VendoredIdentity{{Handle: "b", Ext: []string{"b.yaml"}}, {Handle: "c", Ext: []string{"b.yaml"}}}
			w = []VendoredIdentity{
				{Handle: "a", Ext: []string{"a.yaml"}},
				{Handle: "b", Ext: []string{"b.yaml"}},
				{Handle: "c", Ext: []string{"a.yaml", "b.yaml"}},
			}
		case int:
			// Version and time describe the manifest being written.
			o, p, w = 0, ManifestVersion, ManifestVersion
		case time.Time:
			o, p, w = time.Time{}, when, when
		default:
			t.Fatalf("Manifest.%s: teach this test and Manifest.add the new type", name)
		}
		ov.Field(i).Set(reflect.ValueOf(o))
		pv.Field(i).Set(reflect.ValueOf(p))
		wv.Field(i).Set(reflect.ValueOf(w))
	}

	planned.add(&old)

	assert.Equal(t, want, planned)
}
