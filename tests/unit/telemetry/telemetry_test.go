package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/not-empty/grit-microframework-go/app/config"
	"github.com/not-empty/grit-microframework-go/app/middleware"
	apptelemetry "github.com/not-empty/grit-microframework-go/app/telemetry"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

const (
	callerTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"
	callerSpanID  = "00f067aa0ba902b7"
	fileID        = "01HZX3Y8K9M2N4P6Q7R8S9T0VW"
)

func TestMain(m *testing.M) {
	config.LoadConfig()
	os.Exit(m.Run())
}

func TestDisabledByDefault(t *testing.T) {
	t.Setenv("USE_OTEL", "")
	require.False(t, apptelemetry.Enabled())

	mux := http.NewServeMux()
	require.Same(t, mux, apptelemetry.Handler(mux))

	_, mock, err := sqlmock.NewWithDSN(t.Name(), sqlmock.MonitorPingsOption(true))
	require.NoError(t, err)
	db, err := apptelemetry.SQLOpen("sqlmock", t.Name())
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	mock.ExpectPing()
	require.NoError(t, db.Ping())
	require.NoError(t, mock.ExpectationsWereMet())

	require.NotPanics(t, func() {
		apptelemetry.Init()
		apptelemetry.RecordPanic(context.Background(), "ignored while disabled")
	})
}

func TestEnabledIsExplicitAndCaseInsensitive(t *testing.T) {
	for _, value := range []string{"true", "TRUE", " true "} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("USE_OTEL", value)
			require.True(t, apptelemetry.Enabled())
		})
	}

	for _, value := range []string{"", "false", "1", "yes"} {
		t.Run("off-"+value, func(t *testing.T) {
			t.Setenv("USE_OTEL", value)
			require.False(t, apptelemetry.Enabled())
		})
	}
}

func TestHandlerAndSQLInstrumentationWhenEnabled(t *testing.T) {
	t.Setenv("USE_OTEL", "true")
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(sdktrace.NewTracerProvider()) })

	_, mock, err := sqlmock.NewWithDSN(t.Name())
	require.NoError(t, err)
	db, err := apptelemetry.SQLOpen("sqlmock", t.Name())
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	mock.ExpectQuery(`SELECT id FROM file WHERE id = \?`).
		WithArgs(fileID).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(fileID))

	mux := http.NewServeMux()
	mux.Handle("/file/detail/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var id string
		err := db.QueryRowContext(r.Context(), "SELECT id FROM file WHERE id = ?", strings.TrimPrefix(r.URL.Path, "/file/detail/")).Scan(&id)
		require.NoError(t, err)
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/file/detail/"+fileID, nil)
	req.Header.Set("traceparent", "00-"+callerTraceID+"-"+callerSpanID+"-01")
	rr := httptest.NewRecorder()
	apptelemetry.Handler(mux).ServeHTTP(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	require.NoError(t, mock.ExpectationsWereMet())
	require.NotEmpty(t, recorder.Ended())
}

func TestPanicIsRecordedWhenEnabled(t *testing.T) {
	t.Setenv("USE_OTEL", "true")
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(sdktrace.NewTracerProvider()) })

	mux := http.NewServeMux()
	mux.Handle("/panic", middleware.RecoverMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	})))

	rr := httptest.NewRecorder()
	apptelemetry.Handler(mux).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/panic", nil))
	require.Equal(t, http.StatusInternalServerError, rr.Code)

	spans := recorder.Ended()
	require.Len(t, spans, 1)
	require.Equal(t, codes.Error, spans[0].Status().Code)
	require.NotEmpty(t, spans[0].Events())
}
