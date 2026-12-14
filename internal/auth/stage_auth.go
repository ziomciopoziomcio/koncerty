package auth

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const stageSessionTTL = 24 * time.Hour

type stageSessionPayload struct {
	ConcertID int64 `json:"cid"`
	Exp       int64 `json:"exp"`
}

// HashPassword hashes a stage control password/PIN using bcrypt.
func HashPassword(plain string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// CheckPassword verifies a plaintext password/PIN against a bcrypt hash.
func CheckPassword(hash, plain string) bool {
	if hash == "" || plain == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)) == nil
}

// GenerateRandomPIN produces a cryptographically random numeric PIN of the given length.
func GenerateRandomPIN(length int) (string, error) {
	if length <= 0 {
		length = 6
	}
	const digits = "0123456789"
	out := make([]byte, length)
	for i := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(digits))))
		if err != nil {
			return "", err
		}
		out[i] = digits[n.Int64()]
	}
	return string(out), nil
}

func stageCookieName(concertID int64) string {
	return fmt.Sprintf("koncerty_stage_%d", concertID)
}

// SetStageCookie writes an HttpOnly HMAC-signed cookie scoped to a specific concert ID and path.
func SetStageCookie(w http.ResponseWriter, r *http.Request, concertID int64, slug string, secret []byte) {
	payload, _ := json.Marshal(stageSessionPayload{
		ConcertID: concertID,
		Exp:       time.Now().Add(stageSessionTTL).Unix(),
	})
	http.SetCookie(w, &http.Cookie{
		Name:     stageCookieName(concertID),
		Value:    signPayload(payload, secret),
		Path:     fmt.Sprintf("/s/%s", slug),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
		MaxAge:   int(stageSessionTTL.Seconds()),
	})
}

// ClearStageCookie deletes the stage control session cookie for a concert.
func ClearStageCookie(w http.ResponseWriter, r *http.Request, concertID int64, slug string) {
	http.SetCookie(w, &http.Cookie{
		Name:     stageCookieName(concertID),
		Value:    "",
		Path:     fmt.Sprintf("/s/%s", slug),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
		MaxAge:   -1,
	})
}

// HasStageAccess checks whether the request holds a valid signed stage control cookie for concertID.
func HasStageAccess(r *http.Request, concertID int64, secret []byte) bool {
	c, err := r.Cookie(stageCookieName(concertID))
	if err != nil {
		return false
	}
	raw, ok := verifySigned(c.Value, secret)
	if !ok {
		return false
	}
	var p stageSessionPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return false
	}
	return p.ConcertID == concertID && time.Now().Unix() <= p.Exp
}
