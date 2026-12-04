package dnf

import "testing"

func TestConfigMySQLPoolDefaultsAndOverrides(t *testing.T) {
	c := Config{}
	c.Normalize(nil)
	if c.Repository.MySQLMaxOpenConns != 64 || c.Repository.MySQLMaxIdleConns != 64 {
		t.Fatal(c.Repository)
	}
	c = Config{Repository: RepositoryConfig{MySQLMaxOpenConns: 96, MySQLMaxIdleConns: 12}}
	c.Normalize(nil)
	if c.Repository.MySQLMaxOpenConns != 96 || c.Repository.MySQLMaxIdleConns != 12 {
		t.Fatal("overrides lost")
	}
}
