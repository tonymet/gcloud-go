package rest

import (
	gstorage "github.com/tonymet/gcloud-go/googleapis/storage"
	"testing"
)

type testParams struct {
	arg  gstorage.ObjectAttrs
	want bool
}

var testFixtures = []testParams{
	{gstorage.ObjectAttrs{ContentType: "image/png"}, true},
	{gstorage.ObjectAttrs{ContentType: "application/binary"}, false},
	{gstorage.ObjectAttrs{ContentType: "image/svg+xml"}, true},
}

func BenchmarkStorageFilterImages(b *testing.B) {
	for range b.N {
		StorageFilterImages(&testFixtures[0].arg)
	}
}
func TestStorageFilterImages(t *testing.T) {
	for _, f := range testFixtures {
		if StorageFilterImages(&f.arg) != f.want {
			t.Logf("expect: %t, arg: %s \n", f.want, f.arg.ContentType)
			t.Fail()
		}
	}
}
