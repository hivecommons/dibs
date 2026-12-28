package auth

import (
	"strings"

	"github.com/hivecommons/dibs/pkg/envutil"
)

const adminsEnv = "DIBS_ADMINS"

// HasAdmins reports whether DIBS_ADMINS names at least one login.
func HasAdmins() bool {
	for _, admin := range strings.Split(envutil.Get(adminsEnv), ",") {
		if strings.TrimSpace(admin) != "" {
			return true
		}
	}
	return false
}

// IsAdmin reports whether login is listed in DIBS_ADMINS.
func IsAdmin(login string) bool {
	login = strings.TrimSpace(login)
	if login == "" {
		return false
	}
	for _, admin := range strings.Split(envutil.Get(adminsEnv), ",") {
		if strings.EqualFold(strings.TrimSpace(admin), login) {
			return true
		}
	}
	return false
}
