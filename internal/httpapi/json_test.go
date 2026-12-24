package httpapi

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFlexTimeAcceptsDartAndRFC3339(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want time.Time
	}{
		{
			name: "RFC3339 con Z",
			raw:  `"2026-12-24T10:00:00Z"`,
			want: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
		},
		{
			name: "RFC3339 con offset",
			raw:  `"2026-12-24T05:00:00-05:00"`,
			want: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
		},
		{
			name: "Dart local sin zona",
			raw:  `"2026-12-24T10:00:00.000"`,
			want: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC),
		},
		{
			name: "Dart local con microsegundos",
			raw:  `"2026-12-24T10:00:00.123456"`,
			want: time.Date(2026, 12, 24, 10, 0, 0, 123456000, time.UTC),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got FlexTime
			if err := json.Unmarshal([]byte(tc.raw), &got); err != nil {
				t.Fatalf("Unmarshal(%s): %v", tc.raw, err)
			}
			if !got.Time.Equal(tc.want) {
				t.Fatalf("got %s, want %s", got.Time, tc.want)
			}
		})
	}
}

func TestFlexTimeRejectsInvalid(t *testing.T) {
	for _, raw := range []string{`""`, `"no-es-fecha"`, `123`, `null`} {
		var got FlexTime
		if err := json.Unmarshal([]byte(raw), &got); err == nil {
			t.Fatalf("se esperaba error para %s", raw)
		}
	}
}

func TestFlexTimeMarshalsUTC(t *testing.T) {
	loc := time.FixedZone("UTC-5", -5*60*60)
	value := FlexTime{Time: time.Date(2026, 12, 24, 5, 0, 0, 0, loc)}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if string(raw) != `"2026-12-24T10:00:00Z"` {
		t.Fatalf("got %s", string(raw))
	}
}

func TestValidateCredentials(t *testing.T) {
	if msg := validateEmail(normalizeEmail("  User@Example.COM ")); msg != "" {
		t.Fatalf("correo válido rechazado: %s", msg)
	}
	for _, email := range []string{"", "sin-arroba", "a@b", "a b@c.com"} {
		if msg := validateEmail(email); msg == "" {
			t.Fatalf("correo inválido aceptado: %q", email)
		}
	}
	if msg := validatePassword("12345678"); msg != "" {
		t.Fatalf("contraseña válida rechazada: %s", msg)
	}
	if msg := validatePassword("corta"); msg == "" {
		t.Fatalf("contraseña corta aceptada")
	}
	if msg := validatePassword(strings.Repeat("a", 73)); msg == "" {
		t.Fatalf("contraseña de más de 72 bytes aceptada")
	}
}

func TestBearerToken(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if got := bearerToken(r); got != "" {
		t.Fatalf("sin header: %q", got)
	}
	r.Header.Set("Authorization", "Bearer abc123")
	if got := bearerToken(r); got != "abc123" {
		t.Fatalf("got %q", got)
	}
	r.Header.Set("Authorization", "Basic abc123")
	if got := bearerToken(r); got != "" {
		t.Fatalf("esquema inválido: %q", got)
	}
}

func TestValidateProgressPayload(t *testing.T) {
	valid := func() progressPayload {
		return progressPayload{
			Progress: []progressItem{{
				CardID:       "verb-abase",
				Ease:         2.5,
				IntervalDays: 1,
				Reps:         1,
				LastQuality:  4,
				Due:          FlexTime{Time: time.Now().UTC()},
			}},
			Logs: []logItem{{
				CardID:        "verb-abase",
				Quality:       4,
				ReviewedAt:    FlexTime{Time: time.Now().UTC()},
				IntervalAfter: 1,
			}},
			DisabledCardIDs: []string{"verb-abash", "verb-abash"},
		}
	}

	p := valid()
	if err := validateProgressPayload(&p); err != nil {
		t.Fatalf("payload válido rechazado: %v", err)
	}
	if len(p.DisabledCardIDs) != 1 {
		t.Fatalf("se esperaba deduplicar desactivadas, got %d", len(p.DisabledCardIDs))
	}

	dup := valid()
	dup.Progress = append(dup.Progress, dup.Progress[0])
	if err := validateProgressPayload(&dup); err == nil {
		t.Fatalf("progreso duplicado aceptado")
	}

	badEase := valid()
	badEase.Progress[0].Ease = math.NaN()
	if err := validateProgressPayload(&badEase); err == nil {
		t.Fatalf("ease NaN aceptado")
	}

	badQuality := valid()
	badQuality.Logs[0].Quality = 7
	if err := validateProgressPayload(&badQuality); err == nil {
		t.Fatalf("quality fuera de rango aceptado")
	}
}
