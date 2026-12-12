package database

import "testing"

func TestConnConfigDisablesJIT(t *testing.T) {
	for dsn, want := range map[string]string{
		"postgres://u:p@127.0.0.1:5432/db?sslmode=disable":        "off",
		"postgres://u:p@127.0.0.1:5432/db?sslmode=disable&jit=on": "on",
		"host=127.0.0.1 user=u dbname=db sslmode=disable":         "off",
	} {
		config, err := connConfig(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if got := config.RuntimeParams["jit"]; got != want {
			t.Fatalf("%s: jit=%q, want %q", dsn, got, want)
		}
	}
	if _, err := connConfig("postgres://%zz"); err == nil {
		t.Fatal("invalid DSN accepted")
	}
}
