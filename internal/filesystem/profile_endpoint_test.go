package filesystem

import (
	"net/url"
	"testing"
)

func TestPostgresTablePrefixIdentifiesVolume(t *testing.T) {
	base, _ := url.Parse("postgres://mount@db/files?search_path=work")
	first, _ := url.Parse(base.String() + "&table_prefix=first")
	second, _ := url.Parse(base.String() + "&table_prefix=second&sslmode=require")
	if EndpointID(base) != "postgres://db/files?work" || SchemaEndpointID(first) != EndpointID(base) {
		t.Fatal("changed the persisted volume token scope")
	}
	if EndpointID(first) == EndpointID(second) || EndpointID(first) == EndpointID(base) {
		t.Fatal("different JuiceFS table prefixes share a metadata identity")
	}
}
