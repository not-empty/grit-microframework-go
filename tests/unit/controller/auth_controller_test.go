package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	"path/filepath"
	"testing"

	appctx "github.com/not-empty/grit-microframework-go/app/context"

	"github.com/not-empty/grit-microframework-go/app/config"
	"github.com/not-empty/grit-microframework-go/app/controller"
	"github.com/not-empty/grit-microframework-go/app/helper"
	"github.com/not-empty/jwt-manager-go-lib"
	"github.com/stretchr/testify/require"
)

type fakeJwtManager struct{}

func (f *fakeJwtManager) Generate(audience, subject string, custom map[string]interface{}) string {
	return "fakeToken"
}

func (f *fakeJwtManager) IsValid(token string) (bool, error) {
	return true, nil
}

func (f *fakeJwtManager) IsOnTime(token string) (bool, error) {
	return true, nil
}

func (f *fakeJwtManager) TokenNeedsRefresh(token string) (bool, error) {
	return false, nil
}

func (f *fakeJwtManager) DecodePayload(token string) (map[string]interface{}, error) {
	return map[string]interface{}{}, nil
}

func setAppEnvToLocal() {
	os.Setenv("APP_ENV", "local")
	_ = config.LoadConfig()
}

func setupTokenConfigFile(t *testing.T, content string) (configPath string, teardown func()) {
	tempDir := t.TempDir()
	configDir := filepath.Join(tempDir, "config")

	err := os.Mkdir(configDir, 0755)
	require.NoError(t, err)

	configPath = filepath.Join(configDir, "tokens.json")
	err = os.WriteFile(configPath, []byte(content), 0644)
	require.NoError(t, err)

	return configPath, func() {
		_ = os.Remove(configPath)
	}
}

func TestGenerate_InvalidJSON(t *testing.T) {
	setAppEnvToLocal()
	configPath, teardown := setupTokenConfigFile(t, `{"api": {"secret": "testsecret", "context": "TestApp"}}`)
	defer teardown()

	ctrl := controller.NewAuthController(configPath)

	req := httptest.NewRequest("POST", "/auth/generate", bytes.NewBufferString("invalid json"))
	rr := httptest.NewRecorder()

	ctrl.Generate(rr, req)

	require.Equal(t, http.StatusBadRequest, rr.Code)
	bodyBytes, err := ioutil.ReadAll(rr.Body)
	require.NoError(t, err)
	require.Contains(t, string(bodyBytes), "Invalid JSON")
}

func TestGenerate_InvalidCredentials(t *testing.T) {
	setAppEnvToLocal()
	configPath, teardown := setupTokenConfigFile(t, `{"api": {"secret": "testsecret", "context": "TestApp"}}`)
	defer teardown()

	ctrl := controller.NewAuthController(configPath)

	reqBody, err := json.Marshal(map[string]string{
		"token":  "api",
		"secret": "wrongsecret",
	})
	require.NoError(t, err)

	req := httptest.NewRequest("POST", "/auth/generate", bytes.NewBuffer(reqBody))
	rr := httptest.NewRecorder()

	ctrl.Generate(rr, req)

	require.Equal(t, http.StatusUnauthorized, rr.Code)
	bodyBytes, err := ioutil.ReadAll(rr.Body)
	require.NoError(t, err)
	require.Contains(t, string(bodyBytes), "Invalid credentials")
}

func TestGenerate_Success(t *testing.T) {
	setAppEnvToLocal()

	configPath, teardown := setupTokenConfigFile(t, `{"api": {"secret": "testsecret", "context": "TestApp"}}`)
	defer teardown()

	os.Setenv("JWT_APP_SECRET", "myjwtsecret")
	os.Setenv("JWT_EXPIRE", "3600")
	os.Setenv("JWT_RENEW", "1800")
	defer os.Unsetenv("JWT_APP_SECRET")
	defer os.Unsetenv("JWT_EXPIRE")
	defer os.Unsetenv("JWT_RENEW")

	ctrl := controller.NewAuthController(configPath)

	reqBody, err := json.Marshal(map[string]string{
		"token":  "api",
		"secret": "testsecret",
	})
	require.NoError(t, err)

	req := httptest.NewRequest("POST", "/auth/generate", bytes.NewBuffer(reqBody))
	ctx := context.WithValue(req.Context(), appctx.RequestIDKey, "req-123")
	req = req.WithContext(ctx)
	rr := httptest.NewRecorder()

	ctrl.Generate(rr, req)

	require.Equal(t, http.StatusNoContent, rr.Code)

	token := rr.Header().Get("X-Token")
	expires := rr.Header().Get("X-Expires")
	reqID := rr.Header().Get("X-Request-ID")

	require.NotEmpty(t, token)
	require.NotEmpty(t, expires)
	require.Equal(t, "req-123", reqID)

	_, err = time.Parse("2006-01-02 15:04:05", expires)
	require.NoError(t, err)
}

func TestLoadTokenConfig_AlreadyPopulated(t *testing.T) {
	setAppEnvToLocal()
	prepopulated := map[string]controller.TokenConfig{
		"dummy": {Secret: "dummySecret", Context: "DummyApp"},
	}
	ac := &controller.AuthController{
		Config:     prepopulated,
		ConfigPath: "unused",
	}

	ac.LoadTokenConfig()
	require.Equal(t, prepopulated, ac.Config, "Config should remain unchanged if already populated")
}

func TestLoadTokenConfig_DecodeError(t *testing.T) {
	setAppEnvToLocal()

	configPath, teardown := setupTokenConfigFile(t, `invalid json content`)
	defer teardown()

	ac := &controller.AuthController{
		Config:            make(map[string]controller.TokenConfig),
		ConfigPath:        configPath,
		JWTManagerFactory: nil,
	}

	var panicMessage string
	func() {
		defer func() {
			if r := recover(); r != nil {
				if msg, ok := r.(string); ok {
					panicMessage = msg
				}
			}
		}()

		ac.LoadTokenConfig()
	}()

	require.NotEmpty(t, panicMessage, "Expected panic due to JSON decode error")
	require.Contains(t, panicMessage, "Could not decode tokens config")
}

func TestLoadTokenConfig_NoSources_ShouldPanic(t *testing.T) {
	setAppEnvToLocal()
	t.Setenv("AUTH_TOKENS", "")
	ac := &controller.AuthController{
		Config:     make(map[string]controller.TokenConfig),
		ConfigPath: "nonexistingfile.json",
	}

	require.PanicsWithValue(t,
		"No auth tokens configured: provide nonexistingfile.json or set AUTH_TOKENS",
		ac.LoadTokenConfig,
	)
}

func TestLoadTokenConfig_FileOpenError(t *testing.T) {
	setAppEnvToLocal()
	tempDir := t.TempDir()
	filePath := filepath.Join(tempDir, "file")
	require.NoError(t, os.WriteFile(filePath, []byte("x"), 0644))

	ac := &controller.AuthController{
		Config:     make(map[string]controller.TokenConfig),
		ConfigPath: filepath.Join(filePath, "tokens.json"),
	}

	var panicMessage string
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicMessage, _ = r.(string)
			}
		}()
		ac.LoadTokenConfig()
	}()

	require.Contains(t, panicMessage, "Could not open tokens config")
}

func TestLoadTokenConfig_EnvOnly(t *testing.T) {
	setAppEnvToLocal()
	t.Setenv("AUTH_TOKENS", "adm, my-app")
	t.Setenv("AUTH_TOKEN_ADM_SECRET", "admsecret")
	t.Setenv("AUTH_TOKEN_ADM_CONTEXT", "admin")
	t.Setenv("AUTH_TOKEN_MY_APP_SECRET", "appsecret")

	ac := &controller.AuthController{
		Config:     make(map[string]controller.TokenConfig),
		ConfigPath: filepath.Join(t.TempDir(), "missing.json"),
	}
	ac.LoadTokenConfig()

	require.Equal(t, map[string]controller.TokenConfig{
		"adm":    {Secret: "admsecret", Context: "admin"},
		"my-app": {Secret: "appsecret", Context: "general"},
	}, ac.Config)
}

func TestLoadTokenConfig_FileAndEnv_EnvOverrides(t *testing.T) {
	setAppEnvToLocal()
	configPath, teardown := setupTokenConfigFile(t,
		`{"api": {"secret": "filesecret", "context": "FileApp"}, "other": {"secret": "othersecret", "context": "Other"}}`)
	defer teardown()

	t.Setenv("AUTH_TOKENS", "api,envonly")
	t.Setenv("AUTH_TOKEN_API_SECRET", "envsecret")
	t.Setenv("AUTH_TOKEN_API_CONTEXT", "EnvApp")
	t.Setenv("AUTH_TOKEN_ENVONLY_SECRET", "envonlysecret")

	ac := &controller.AuthController{
		Config:     make(map[string]controller.TokenConfig),
		ConfigPath: configPath,
	}
	ac.LoadTokenConfig()

	require.Equal(t, map[string]controller.TokenConfig{
		"api":     {Secret: "envsecret", Context: "EnvApp"},
		"other":   {Secret: "othersecret", Context: "Other"},
		"envonly": {Secret: "envonlysecret", Context: "general"},
	}, ac.Config)
}

func TestLoadTokenConfig_EnvMissingSecret_ShouldPanic(t *testing.T) {
	setAppEnvToLocal()
	t.Setenv("AUTH_TOKENS", "adm")
	t.Setenv("AUTH_TOKEN_ADM_SECRET", "")

	ac := &controller.AuthController{
		Config:     make(map[string]controller.TokenConfig),
		ConfigPath: filepath.Join(t.TempDir(), "missing.json"),
	}

	require.PanicsWithValue(t,
		`Token "adm" is listed in AUTH_TOKENS but AUTH_TOKEN_ADM_SECRET is not set`,
		ac.LoadTokenConfig,
	)
}

func TestLoadTokenConfig_RejectsInvalidMergedTokens(t *testing.T) {
	tests := []struct {
		name    string
		content string
		message string
	}{
		{
			name:    "empty secret",
			content: `{"api": {"secret": "", "context": "general"}}`,
			message: `Auth token "api" must have a non-placeholder secret`,
		},
		{
			name:    "placeholder secret",
			content: `{"api": {"secret": "<replace-with-a-secret>", "context": "general"}}`,
			message: `Auth token "api" must have a non-placeholder secret`,
		},
		{
			name:    "empty context",
			content: `{"api": {"secret": "real-secret", "context": ""}}`,
			message: `Auth token "api" must have a context`,
		},
		{
			name:    "surrounding name whitespace",
			content: `{" api ": {"secret": "real-secret", "context": "general"}}`,
			message: "Auth token names cannot be empty or have surrounding whitespace",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setAppEnvToLocal()
			configPath, teardown := setupTokenConfigFile(t, tt.content)
			defer teardown()
			ctrl := controller.NewAuthController(configPath)

			require.PanicsWithValue(t, tt.message, ctrl.LoadTokenConfig)
		})
	}
}

func TestTokenEnvName(t *testing.T) {
	require.Equal(t, "ADM", controller.TokenEnvName("adm"))
	require.Equal(t, "MY_APP_V2", controller.TokenEnvName("my-app.v2"))
}

func TestGenerate_SuccessWithEnvTokens(t *testing.T) {
	setAppEnvToLocal()
	t.Setenv("AUTH_TOKENS", "envapi")
	t.Setenv("AUTH_TOKEN_ENVAPI_SECRET", "envsecret")

	ctrl := controller.NewAuthController(filepath.Join(t.TempDir(), "missing.json"))
	ctrl.JWTManagerFactory = func(secret, context string, expire, renew int64) jwt_manager.Manager {
		return &fakeJwtManager{}
	}

	req := httptest.NewRequest("POST", "/auth/generate",
		bytes.NewBufferString(`{"token": "envapi", "secret": "envsecret"}`))
	rr := httptest.NewRecorder()

	ctrl.Generate(rr, req)

	require.Equal(t, http.StatusNoContent, rr.Code)
	require.Equal(t, "fakeToken", rr.Header().Get("X-Token"))
}

func TestGenerate_NoTokensConfigured_ReturnsError(t *testing.T) {
	setAppEnvToLocal()
	t.Setenv("AUTH_TOKENS", "")

	ctrl := controller.NewAuthController(filepath.Join(t.TempDir(), "missing.json"))

	req := httptest.NewRequest("POST", "/auth/generate",
		bytes.NewBufferString(`{"token": "api", "secret": "x"}`))
	rr := httptest.NewRecorder()

	ctrl.Generate(rr, req)

	require.Equal(t, http.StatusInternalServerError, rr.Code)
	require.Contains(t, rr.Body.String(), "No auth tokens configured")
}

func TestNewAuthController_DefaultConfigPath(t *testing.T) {
	setAppEnvToLocal()

	ac := &controller.AuthController{}
	defer func() {
		_ = recover()
		require.Equal(t, "config/tokens.json", ac.ConfigPath)
	}()

	ac = controller.NewAuthController("")
}

func TestLoadTokenConfig_ProjectRootError_ShouldPanic(t *testing.T) {
	setAppEnvToLocal()

	originalGetProjectRoot := helper.GetProjectRoot
	helper.GetProjectRoot = func() (string, error) {
		return "", fmt.Errorf("simulated project root error")
	}
	defer func() { helper.GetProjectRoot = originalGetProjectRoot }()

	ac := &controller.AuthController{
		Config:     nil,
		ConfigPath: "",
	}

	var panicMessage string
	func() {
		defer func() {
			if r := recover(); r != nil {
				if msg, ok := r.(string); ok {
					panicMessage = msg
				} else {
					panicMessage = "panic not a string"
				}
			}
		}()

		ac.LoadTokenConfig()
	}()

	require.NotEmpty(t, panicMessage, "Expected panic due to GetProjectRoot error")
	require.Contains(t, panicMessage, "Could not find project root: simulated project root error", "Panic should mention project root error")
}

func TestGenerate_InternalError(t *testing.T) {
	setAppEnvToLocal()
	configPath, teardown := setupTokenConfigFile(t, `{"api": {"secret": "testsecret", "context": "TestApp"}}`)
	defer teardown()

	os.Setenv("JWT_APP_SECRET", "myjwtsecret")
	os.Setenv("JWT_EXPIRE", "3600")
	os.Setenv("JWT_RENEW", "1800")
	defer os.Unsetenv("JWT_APP_SECRET")
	defer os.Unsetenv("JWT_EXPIRE")
	defer os.Unsetenv("JWT_RENEW")

	ctrl := controller.NewAuthController(configPath)

	ctrl.GenerateOverride = func(w http.ResponseWriter, r *http.Request) error {
		return fmt.Errorf("test internal error")
	}

	req := httptest.NewRequest("POST", "/auth/generate", bytes.NewBufferString(`{"token": "api", "secret": "testsecret"}`))
	req = req.WithContext(context.Background())
	rr := httptest.NewRecorder()

	ctrl.Generate(rr, req)

	require.Equal(t, http.StatusInternalServerError, rr.Code)

	body, err := ioutil.ReadAll(rr.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), "test internal error", "Expected error message in response")
}
