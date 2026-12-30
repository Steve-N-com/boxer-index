package main

import (
	"errors"
	"net/url"
	"os"
)

// databaseDSN preserves complete URL/DSN configurations and optionally adds a
// password from a separate secret. The password never needs to be in stack.yml.
func databaseDSN() (string, error) {
	dsn := secret("DATABASE_URL")
	if dsn == "" {
		return "", errors.New("DATABASE_URL or DATABASE_URL_FILE is required")
	}
	if os.Getenv("DATABASE_PASSWORD_FILE") == "" && os.Getenv("DATABASE_PASSWORD") == "" {
		return dsn, nil
	}
	password := secret("DATABASE_PASSWORD")
	if password == "" {
		return "", errors.New("DATABASE_PASSWORD secret is empty")
	}
	// Use URL encoding rather than string interpolation: passwords may contain
	// characters with special meanings in a PostgreSQL connection URI.
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" || u.User == nil || u.User.Username() == "" {
		return "", errors.New("DATABASE_PASSWORD requires a PostgreSQL URL with a host and username")
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", errors.New("invalid DATABASE_URL query parameters")
	}
	if _, present := u.User.Password(); present || query.Has("password") {
		return "", errors.New("do not specify a password both in DATABASE_URL and separately")
	}
	u.User = url.UserPassword(u.User.Username(), password)
	return u.String(), nil
}
