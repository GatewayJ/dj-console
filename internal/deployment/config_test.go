package deployment

import (
	"net/url"
	"testing"
)

func TestSharedPostgresEndpoint(t *testing.T) {
	const endpoint = "postgres://[::1]:5432?sslmode=require&connect_timeout=8"
	pg := deploymentPostgres{
		Endpoint: endpoint,
		Console:  consoleDatabase{databaseLogin: databaseLogin{Database: "console_db", Username: "console_owner", Password: "catalog-value"}},
		Metadata: &databaseLogin{Database: "volume db", Username: "volume@owner", Password: "VOLUME_PASSWORD"},
	}
	cfg := Config{CreateDefaults: &Defaults{}}
	if err := pg.resolve(&cfg); err != nil {
		t.Fatal(err)
	}
	check := func(raw, env string, want databaseLogin) {
		t.Helper()
		u, err := url.Parse(raw)
		if err != nil || u.Host != "[::1]:5432" || u.User.Username() != want.Username || u.Path != "/"+want.Database ||
			u.Query().Get("sslmode") != "require" || u.Query().Get("connect_timeout") != "8" || env != want.Password {
			t.Fatal("incorrect database binding")
		}
	}
	check(cfg.StateStore.URL, cfg.StateStore.Password, pg.Console.databaseLogin)
	check(cfg.CreateDefaults.MetaURL, cfg.CreateDefaults.MetaPassword, *pg.Metadata)
	for _, endpoint := range []string{"postgres://user@db", "postgres://db/volume", "postgres://db?host=other"} {
		pg.Endpoint = endpoint
		cfg = Config{CreateDefaults: &Defaults{}}
		if err := pg.resolve(&cfg); err == nil {
			t.Fatal("accepted ambiguous endpoint")
		}
	}
}
