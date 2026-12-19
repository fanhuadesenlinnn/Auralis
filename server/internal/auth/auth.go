package auth

import (
	"crypto/md5"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strings"

	"openmusic/server/internal/model"
)

// UserLookup resolves a username to a User record.
type UserLookup func(username string) (model.User, bool)

// VerifySubsonic validates Subsonic/OpenSubsonic authentication parameters from
// either URL query parameters or POST form data (formPost extension) against a single admin credential.
func VerifySubsonic(r *http.Request, expectedUser, expectedPass string) bool {
	_, ok := AuthenticateSubsonic(r, func(u string) (model.User, bool) {
		if expectedUser != "" && subtle.ConstantTimeCompare([]byte(u), []byte(expectedUser)) == 1 {
			return model.User{Username: expectedUser, Password: expectedPass, Role: model.RoleAdmin}, true
		}
		return model.User{}, false
	})
	return ok
}

// AuthenticateSubsonic validates Subsonic/OpenSubsonic credentials against a multi-user lookup.
func AuthenticateSubsonic(r *http.Request, lookup UserLookup) (model.User, bool) {
	if lookup == nil {
		return model.User{}, false
	}
	username := strings.TrimSpace(r.FormValue("u"))
	if username == "" {
		return model.User{}, false
	}
	user, ok := lookup(username)
	if !ok {
		return model.User{}, false
	}

	// Token + Salt mode
	if token := r.FormValue("t"); token != "" {
		salt := r.FormValue("s")
		if salt == "" {
			return model.User{}, false
		}
		sum := md5.Sum([]byte(user.Password + salt))
		expectedToken := hex.EncodeToString(sum[:])
		if subtle.ConstantTimeCompare([]byte(strings.ToLower(token)), []byte(expectedToken)) == 1 {
			return user, true
		}
		return model.User{}, false
	}

	// Password mode (plaintext or enc:<hex>)
	if pwd := r.FormValue("p"); pwd != "" {
		if strings.HasPrefix(pwd, "enc:") {
			decoded, err := hex.DecodeString(strings.TrimPrefix(pwd, "enc:"))
			if err != nil {
				return model.User{}, false
			}
			pwd = string(decoded)
		}
		if subtle.ConstantTimeCompare([]byte(pwd), []byte(user.Password)) == 1 {
			return user, true
		}
	}

	return model.User{}, false
}

// VerifyBasicAuth validates HTTP Basic Authentication credentials against a single admin account.
func VerifyBasicAuth(r *http.Request, expectedUser, expectedPass string) bool {
	_, ok := AuthenticateBasicAuth(r, func(u string) (model.User, bool) {
		if expectedUser != "" && subtle.ConstantTimeCompare([]byte(u), []byte(expectedUser)) == 1 {
			return model.User{Username: expectedUser, Password: expectedPass, Role: model.RoleAdmin}, true
		}
		return model.User{}, false
	})
	return ok
}

// AuthenticateBasicAuth validates HTTP Basic Auth against a multi-user lookup.
func AuthenticateBasicAuth(r *http.Request, lookup UserLookup) (model.User, bool) {
	if lookup == nil {
		return model.User{}, false
	}
	username, pass, ok := r.BasicAuth()
	if !ok || strings.TrimSpace(username) == "" {
		return model.User{}, false
	}
	user, found := lookup(username)
	if !found {
		return model.User{}, false
	}
	if subtle.ConstantTimeCompare([]byte(pass), []byte(user.Password)) == 1 {
		return user, true
	}
	return model.User{}, false
}
