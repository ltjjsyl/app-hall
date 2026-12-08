package controlplane

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// LiveKitVideoGrant follows LiveKit's official JWT VideoGrant specification.
type LiveKitVideoGrant struct {
	RoomJoin       bool   `json:"roomJoin"`
	Room           string `json:"room"`
	CanPublish     bool   `json:"canPublish"`
	CanSubscribe   bool   `json:"canSubscribe"`
	CanPublishData bool   `json:"canPublishData"`
}

// LiveKitClaims represents the RFC 7519 JWT payload used to authenticate
// mobile viewers and Mac streamers against a LiveKit WebRTC SFU server.
type LiveKitClaims struct {
	Issuer   string            `json:"iss"`
	Subject  string            `json:"sub"`
	JwtID    string            `json:"jti"`
	IssuedAt int64             `json:"iat"`
	NotBefore int64            `json:"nbf"`
	Expires  int64             `json:"exp"`
	Name     string            `json:"name,omitempty"`
	Metadata string            `json:"metadata,omitempty"`
	Video    LiveKitVideoGrant `json:"video"`
}

// SignLiveKitToken generates a standards-compliant HS256 JWT token for LiveKit SFU.
func SignLiveKitToken(apiKey, apiSecret string, claims LiveKitClaims) (string, error) {
	if apiKey == "" || apiSecret == "" {
		return "", errors.New("livekit apiKey and apiSecret must not be empty")
	}
	claims.Issuer = apiKey

	headerJSON := []byte(`{"alg":"HS256","typ":"JWT"}`)
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("marshal claims: %w", err)
	}

	enc := base64.RawURLEncoding
	signingInput := enc.EncodeToString(headerJSON) + "." + enc.EncodeToString(payloadJSON)

	mac := hmac.New(sha256.New, []byte(apiSecret))
	mac.Write([]byte(signingInput))
	sig := enc.EncodeToString(mac.Sum(nil))

	return signingInput + "." + sig, nil
}

// VerifyLiveKitToken validates signature and expiry of an HS256 LiveKit JWT token.
func VerifyLiveKitToken(token, apiSecret string, now time.Time) (*LiveKitClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed jwt token")
	}

	signingInput := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, []byte(apiSecret))
	mac.Write([]byte(signingInput))
	expectedSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("decode signature: %w", err)
	}
	if !hmac.Equal(mac.Sum(nil), expectedSig) {
		return nil, errors.New("invalid jwt signature")
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("decode payload: %w", err)
	}

	var claims LiveKitClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return nil, fmt.Errorf("unmarshal claims: %w", err)
	}
	if claims.Expires > 0 && now.Unix() > claims.Expires {
		return nil, errors.New("jwt token expired")
	}
	return &claims, nil
}
