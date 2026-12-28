package auth

import "testing"

func TestHasAdmins(t *testing.T) {
	for value, want := range map[string]bool{"": false, " , ,": false, "octocat": true, " ,octocat": true} {
		t.Setenv(adminsEnv, value)
		t.Setenv("IDEATE_ADMINS", "")
		if got := HasAdmins(); got != want {
			t.Errorf("HasAdmins() with %q = %v, want %v", value, got, want)
		}
	}
}
