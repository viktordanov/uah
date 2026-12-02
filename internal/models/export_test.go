package models

// Enrich is enrich, for tests.
var Enrich = enrich

// Profiles is the profile table, for tests.
func Profiles() []Profile { return append([]Profile(nil), profiles...) }
