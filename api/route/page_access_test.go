package route

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"

	"github.com/caitun/inferkit/api/base"
	"github.com/caitun/inferkit/services/apitoken"
	"github.com/caitun/inferkit/services/imagefilter"
	"github.com/caitun/inferkit/services/ocr"
)

const (
	testPageUsername   = "page-admin"
	testPagePassword   = "test-only-page-access-password"
	testPageAPISecret  = "test-only-existing-api-signing-secret"
	testPageAPIIssuer  = "page-api-regression"
	testPageBearerAuth = "bearer"
	testPageBasicAuth  = "basic"
)

func pageAccessRouter(t *testing.T, password string) *gin.Engine {
	t.Helper()
	previousPage, previousReview := pageAuth, imageReviewAuth
	previousConfig, previousEnabled := configCenterAuth, configCenterIsEnabled
	previousSecret, previousKey := jwtSecret, publicKey
	t.Cleanup(func() {
		pageAuth, imageReviewAuth = previousPage, previousReview
		configCenterAuth, configCenterIsEnabled = previousConfig, previousEnabled
		jwtSecret, publicKey = previousSecret, previousKey
	})
	for key, value := range map[string]any{
		"image.review.username": testPageUsername, "image.review.password": password,
		"image.review.enabled": false, "configcenter.enabled": true,
		"configcenter.username": testConfigCenterUsername, "configcenter.password": testConfigCenterPassword,
		"db.database": "", "auth.api.secret": testPageAPISecret,
		"auth.api.audience": testPageAPIIssuer, "auth.api.issuers": []string{testPageAPIIssuer},
	} {
		previous := viper.Get(key)
		viper.Set(key, value)
		t.Cleanup(func() { viper.Set(key, previous) })
	}
	engine := gin.New()
	engine.HTMLRender = base.NewRender()
	// Zero-value services expose document routes and reject inference at admission;
	// these access-control tests never load a model or contact a database.
	InitRoute(base.NewRouter(engine), new(imagefilter.Service), nil, false, new(ocr.Service), nil, nil)
	return engine
}

func pageAccessToken(t *testing.T) string {
	t.Helper()
	token, err := apitoken.Issue(apitoken.Settings{
		Secret: []byte(testPageAPISecret), Audience: testPageAPIIssuer,
		Issuers: []string{testPageAPIIssuer}, Lifetime: time.Hour,
	}, "existing-api-client", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestPagesRequireReviewBasicAuth(t *testing.T) {
	router := pageAccessRouter(t, testPagePassword)
	token := pageAccessToken(t)
	for _, path := range []string{"/", "/image-filter", "/ocr"} {
		for _, credential := range []string{"anonymous", "wrong-user", "wrong-password", testPageBearerAuth, testPageBasicAuth} {
			t.Run(path+"/"+credential, func(t *testing.T) {
				assertPageAccess(t, router, path, credential, token)
			})
		}
	}
}

func assertPageAccess(t *testing.T, router http.Handler, path, credential, token string) {
	t.Helper()
	request, want := pageAccessRequest(t, path, credential, token)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("page %s: got %d, want %d", path, response.Code, want)
	}
	if want == http.StatusUnauthorized && response.Header().Get("WWW-Authenticate") != testBasicAuthChallenge {
		t.Fatal("page must challenge for Basic authentication")
	}
	if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Vary") != "Authorization" {
		t.Fatal("authenticated documents and rejected requests must not be cached")
	}
}

func pageAccessRequest(t *testing.T, path, credential, token string) (*http.Request, int) {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	request.Header.Set("Accept", "application/json")
	want := http.StatusUnauthorized
	switch credential {
	case testPageBasicAuth:
		request.SetBasicAuth(testPageUsername, testPagePassword)
		want = http.StatusOK
		if path == "/" {
			want = http.StatusForbidden // The homepage still requires its existing user login.
		}
	case "wrong-password":
		request.SetBasicAuth(testPageUsername, "wrong-page-password")
	case "wrong-user":
		request.SetBasicAuth("other-page-user", testPagePassword)
	case testPageBearerAuth:
		request.Header.Set("Authorization", "Bearer "+token)
	}
	return request, want
}

func TestPageAuthPreservesConfigCenterAccount(t *testing.T) {
	router := pageAccessRouter(t, testPagePassword)
	for _, account := range []struct {
		username, password string
		status             int
	}{
		{testConfigCenterUsername, testConfigCenterPassword, http.StatusOK},
		{testPageUsername, testPagePassword, http.StatusUnauthorized},
	} {
		request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/config-center", nil)
		request.SetBasicAuth(account.username, account.password)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != account.status {
			t.Fatalf("config center account %q: got %d, want %d", account.username, response.Code, account.status)
		}
	}
}

func TestPageCredentialsFailClosedWithoutStoppingAPIs(t *testing.T) {
	for _, scenario := range []struct{ name, password string }{
		{"missing", ""}, {"weak", "short"}, {"configured", testPagePassword},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			router := pageAccessRouter(t, scenario.password)
			if scenario.password != testPagePassword {
				assertPagesUnavailable(t, router)
			}
			assertExistingAPIAccess(t, router, pageAccessToken(t))
		})
	}
}

func assertPagesUnavailable(t *testing.T, router http.Handler) {
	t.Helper()
	for _, path := range []string{"/", "/image-filter", "/ocr"} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("unconfigured page %s: %d", path, response.Code)
		}
	}
}

func assertExistingAPIAccess(t *testing.T, router http.Handler, token string) {
	t.Helper()
	for _, path := range []string{"/api/", "/api/image/filter", "/api/image/filter/libvips", "/api/image/filter/go", "/api/image/ocr"} {
		for _, credential := range []string{"anonymous", testPageBasicAuth, testPageBearerAuth} {
			assertExistingAPIRequest(t, router, path, credential, token)
		}
	}
	// An invalid format reaches the real runtime adapter but stops before database
	// access. Basic credentials must not intercept this API's existing validation.
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/config-center/api/runtime/test/production?format=invalid", nil)
	request.Header.Set("Accept", "application/json")
	request.SetBasicAuth(testPageUsername, testPagePassword)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusUnprocessableEntity || response.Header().Get("WWW-Authenticate") != "" {
		t.Fatalf("runtime API unexpectedly requires Basic Auth: %d %s", response.Code, response.Header().Get("WWW-Authenticate"))
	}
}

func assertExistingAPIRequest(t *testing.T, router http.Handler, path, credential, token string) {
	t.Helper()
	method, success := http.MethodPost, http.StatusTooManyRequests
	if path == "/api/" {
		method, success = http.MethodGet, http.StatusOK
	}
	request := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	want := http.StatusForbidden
	if credential == testPageBearerAuth {
		request.Header.Set("Authorization", "Bearer "+token)
		want = success
	}
	if credential == testPageBasicAuth {
		request.SetBasicAuth(testPageUsername, testPagePassword)
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != want || response.Header().Get("WWW-Authenticate") != "" {
		t.Fatalf("existing API %s with %s: got %d, want %d; challenge=%q", path, credential, response.Code, want, response.Header().Get("WWW-Authenticate"))
	}
}
