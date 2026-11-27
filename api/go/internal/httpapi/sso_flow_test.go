package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/gofiber/fiber/v3"
)

// fakeIdP is a minimal OpenID provider signing RS256 ID tokens.
type fakeIdP struct {
	server   *httptest.Server
	key      *rsa.PrivateKey
	signer   *rsa.PrivateKey // key actually used to sign (differs for forgery cases)
	claims   map[string]any  // ID-token claims
	userinfo map[string]any
	omitID   bool
	verifier string // expected PKCE verifier
	sawBasic bool
}

func newFakeIdP(t *testing.T) *fakeIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	idp := &fakeIdP{key: key, signer: key}
	mux := http.NewServeMux()
	idp.server = httptest.NewServer(mux)
	t.Cleanup(idp.server.Close)
	base := idp.server.URL
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": base, "authorization_endpoint": base + "/authorize", "token_endpoint": base + "/token",
			"userinfo_endpoint": base + "/userinfo", "jwks_uri": base + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &idp.key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		id, secret, basic := r.BasicAuth()
		idp.sawBasic = basic && id == "client" && secret == "s3cret"
		if r.Form.Get("code") != "good-code" || r.Form.Get("code_verifier") != idp.verifier || !idp.sawBasic {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		body := map[string]any{"access_token": "at-123", "token_type": "Bearer", "expires_in": 300}
		if !idp.omitID {
			body["id_token"] = idp.sign(t)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer at-123" {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(idp.userinfo)
	})
	now := time.Now()
	idp.claims = map[string]any{"iss": base, "aud": "client", "sub": "user-1", "nonce": "n0nce",
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix()}
	idp.userinfo = map[string]any{"sub": "user-1", "email": "a@example.com", "email_verified": true, "preferred_username": "alice"}
	return idp
}

func (idp *fakeIdP) sign(t *testing.T) string {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: idp.signer}, (&jose.SignerOptions{}).WithHeader("kid", "k1").WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	token, err := jwt.Signed(signer).Claims(idp.claims).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func (idp *fakeIdP) exchange(t *testing.T, nonce string) (*ssoIdentity, error) {
	t.Helper()
	app := &ssoApp{ProviderID: "Corp", ClientID: "client", Secret: "s3cret", Settings: json.RawMessage(`{"server_url":"` + idp.server.URL + `"}`)}
	discovery, err := ssoDiscover(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	h := &ssoHandlers{Server: &Server{}, apiBase: "https://rmm.example.com/api"}
	idp.verifier = "verifier-0123456789-0123456789-0123456789-01"
	return ssoExchange(context.Background(), h.oauthConfig(app, discovery), discovery, "good-code", idp.verifier, nonce)
}

func TestSSOExchangeVerifiesIDToken(t *testing.T) {
	idp := newFakeIdP(t)
	identity, err := idp.exchange(t, "n0nce")
	if err != nil {
		t.Fatalf("valid login rejected: %v", err)
	}
	if identity.Subject != "user-1" || identity.Email != "a@example.com" || !identity.EmailVerified || identity.Claims["preferred_username"] != "alice" || !idp.sawBasic {
		t.Fatalf("unexpected identity %+v", identity)
	}

	cases := map[string]func(*fakeIdP){
		"wrong nonce":     func(i *fakeIdP) { i.claims["nonce"] = "other" },
		"wrong audience":  func(i *fakeIdP) { i.claims["aud"] = "someone-else" },
		"wrong issuer":    func(i *fakeIdP) { i.claims["iss"] = "https://evil.example.com" },
		"expired":         func(i *fakeIdP) { i.claims["exp"] = time.Now().Add(-time.Hour).Unix() },
		"missing id":      func(i *fakeIdP) { i.omitID = true },
		"subject differs": func(i *fakeIdP) { i.userinfo["sub"] = "user-2" },
		"forged signature": func(i *fakeIdP) {
			other, _ := rsa.GenerateKey(rand.Reader, 2048)
			i.signer = other
		},
		"access token hash": func(i *fakeIdP) { i.claims["at_hash"] = "AAAAAAAAAAAAAAAAAAAAAA" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			idp := newFakeIdP(t)
			mutate(idp)
			if identity, err := idp.exchange(t, "n0nce"); err == nil {
				t.Fatalf("accepted %+v", identity)
			}
		})
	}
	t.Run("valid access token hash", func(t *testing.T) {
		idp := newFakeIdP(t)
		sum := sha256.Sum256([]byte("at-123"))
		idp.claims["at_hash"] = base64.RawURLEncoding.EncodeToString(sum[:16])
		if _, err := idp.exchange(t, "n0nce"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("empty nonce", func(t *testing.T) {
		idp := newFakeIdP(t)
		idp.claims["nonce"] = ""
		if _, err := idp.exchange(t, ""); err == nil {
			t.Fatal("accepted a token without nonce")
		}
	})
}

func TestSSODiscoveryRequiresHTTPS(t *testing.T) {
	for _, raw := range []string{"http://idp.example.com", "ftp://idp.example.com", "https://user:pw@idp.example.com"} {
		app := &ssoApp{Settings: json.RawMessage(`{"server_url":"` + raw + `"}`)}
		if _, err := ssoDiscover(context.Background(), app); err == nil {
			t.Fatalf("%s accepted", raw)
		}
	}
	if !ssoSafeURL("http://127.0.0.1:9/x") || !ssoSafeURL("https://idp.example.com") || ssoSafeURL("http://10.0.0.1/") {
		t.Fatal("unexpected URL policy")
	}
}

func TestSSOCallbackAllowlist(t *testing.T) {
	h := &ssoHandlers{origins: []string{"https://rmm.example.com"}, apiBase: "https://api.example.com"}
	for raw, want := range map[string]bool{
		"https://rmm.example.com/account/provider/callback": true,
		"https://RMM.example.com/x?y=1":                     true,
		"https://rmm.example.com.evil.com/cb":               false,
		"https://evil.com/cb":                               false,
		"/account/provider/callback":                        false,
		"//evil.com/cb":                                     false,
		"https://rmm.example.com@evil.com/cb":               false,
		"http://rmm.example.com/cb":                         false,
		"https://rmm.example.com/cb#frag":                   false,
		"javascript:alert(1)":                               false,
	} {
		if got := h.allowedCallback(raw); got != want {
			t.Errorf("allowedCallback(%q) = %v", raw, got)
		}
	}
}

func TestCSRFSecretUnmask(t *testing.T) {
	secret := strings.Repeat("aB3", 10) + "zZ"
	mask := "0123456789abcdefghijABCDEFGHIJxy"
	// Django's _mask_cipher_secret.
	cipher := make([]byte, 32)
	for i := range cipher {
		x, y := strings.IndexByte(csrfChars, secret[i]), strings.IndexByte(csrfChars, mask[i])
		cipher[i] = csrfChars[(x+y)%len(csrfChars)]
	}
	if got, ok := csrfSecret(mask + string(cipher)); !ok || got != secret {
		t.Fatalf("unmask = %q %v", got, ok)
	}
	for _, bad := range []string{"", "short", strings.Repeat("a", 31), strings.Repeat("!", 32)} {
		if _, ok := csrfSecret(bad); ok {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestSSOCSRFCheck(t *testing.T) {
	h := &ssoHandlers{Server: &Server{}, origins: []string{"https://rmm.example.com"}, apiBase: "https://api.example.com"}
	app := fiber.New()
	app.Post("/", func(c fiber.Ctx) error { return c.SendString(h.csrfFailure(c, c.FormValue("csrfmiddlewaretoken"))) })
	token := strings.Repeat("Ab1", 10) + "xy"
	for name, tc := range map[string]struct {
		origin, referer, cookie, form string
		ok                            bool
	}{
		"valid":          {"https://rmm.example.com", "", token, token, true},
		"api origin":     {"https://api.example.com", "", token, token, true},
		"foreign origin": {"https://evil.com", "", token, token, false},
		"referer only":   {"", "https://rmm.example.com/login", token, token, true},
		"no origin":      {"", "", token, token, false},
		"no cookie":      {"https://rmm.example.com", "", "", token, false},
		"mismatch":       {"https://rmm.example.com", "", token, strings.Repeat("x", 32), false},
		"empty token":    {"https://rmm.example.com", "", token, "", false},
	} {
		req := httptest.NewRequest("POST", "/", strings.NewReader("csrfmiddlewaretoken="+tc.form))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.referer != "" {
			req.Header.Set("Referer", tc.referer)
		}
		if tc.cookie != "" {
			req.AddCookie(&http.Cookie{Name: "csrftoken", Value: tc.cookie})
		}
		response, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(response.Body)
		if (len(body) == 0) != tc.ok {
			t.Errorf("%s: failure %q", name, body)
		}
	}
}

func TestSSOProviderHelpers(t *testing.T) {
	for name, want := range map[string]string{"My Corp IdP!": "My-Corp-IdP", "Ünïcode Name": "ncode-Name", "tab\tname": "tab\tname"} {
		if got := ssoProviderID(name); got != want {
			t.Errorf("ssoProviderID(%q) = %q, want %q", name, got, want)
		}
	}
	for raw, falsy := range map[string]bool{"null": true, "0": true, `""`: true, "false": true, "[]": true, "{}": true, "0.0": true, "3": false, `"0"`: false, `"x"`: false} {
		if jsonFalsy(json.RawMessage(raw)) != falsy {
			t.Errorf("jsonFalsy(%s)", raw)
		}
	}
	for raw, want := range map[string][2]bool{"true": {true, true}, `"False"`: {false, true}, "1": {true, true}, `"yes"`: {false, false}, "null": {false, false}} {
		value, ok := djangoBool(json.RawMessage(raw))
		if value != want[0] || ok != want[1] {
			t.Errorf("djangoBool(%s) = %v %v", raw, value, ok)
		}
	}
	if ssoIcon("https://login.microsoftonline.com/x") != "mdi-microsoft" || ssoIcon("https://idp.corp") != "mdi-key" {
		t.Fatal("icon mapping")
	}
}

func TestSSOAutoConnectRefusesSuperuser(t *testing.T) {
	if privileged, err := ssoPrivilegedUser(nil, &accounts.User{IsSuperuser: true}); err != nil || !privileged {
		t.Fatal("superuser must never be auto-connected by IdP email")
	}
	if privileged, err := ssoPrivilegedUser(nil, &accounts.User{}); err != nil || privileged {
		t.Fatal("roleless user is not privileged")
	}
}
