package conf

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"
)

type benchDB struct {
	URL      string        `json:"url" env:"DB_URL" default:"postgres://localhost/app" secret:"true"`
	MaxConns int           `json:"max_conns" env:"DB_MAX_CONNS" default:"20"`
	MinConns int           `json:"min_conns" env:"DB_MIN_CONNS" default:"2"`
	Timeout  time.Duration `json:"timeout" env:"DB_TIMEOUT" default:"5s"`
}

type benchHTTP struct {
	Addr         string        `json:"addr" env:"HTTP_ADDR" default:":8080"`
	ReadTimeout  time.Duration `json:"read_timeout" env:"HTTP_READ_TIMEOUT" default:"10s"`
	WriteTimeout time.Duration `json:"write_timeout" env:"HTTP_WRITE_TIMEOUT" default:"10s"`
	IdleTimeout  time.Duration `json:"idle_timeout" env:"HTTP_IDLE_TIMEOUT" default:"60s"`
	CORS         []string      `json:"cors" env:"HTTP_CORS" default:"https://a.example,https://b.example"`
}

type benchConfig struct {
	Name     string            `json:"name" env:"NAME" default:"app"`
	Env      string            `json:"env" env:"ENV" default:"dev"`
	Debug    bool              `json:"debug" env:"DEBUG"`
	Workers  int               `json:"workers" env:"WORKERS" default:"8"`
	Rate     float64           `json:"rate" env:"RATE" default:"0.5"`
	Level    slog.Level        `json:"level" env:"LEVEL" default:"info"`
	Labels   map[string]string `json:"labels" env:"LABELS" default:"team=core,tier=1"`
	Token    string            `json:"token" env:"TOKEN" secret:"true"`
	Region   string            `json:"region" env:"REGION" default:"eu-west-1"`
	Shutdown time.Duration     `json:"shutdown" env:"SHUTDOWN" default:"15s"`
	HTTP     benchHTTP         `json:"http"`
	DB       benchDB           `json:"db"`
}

var benchEnv = mapLookup(map[string]string{
	"APP_ENV": "prod", "APP_WORKERS": "32", "APP_TOKEN": "s3cret",
	"APP_HTTP_ADDR": ":9090", "APP_DB_URL": "postgres://db/app", "APP_DB_MAX_CONNS": "50",
})

func BenchmarkLoad(b *testing.B) {
	path := writeFile(b, "bench.json", `{
		"name": "bench", "debug": true, "workers": 16,
		"http": {"read_timeout": "5s", "cors": ["https://c.example"]},
		"db": {"min_conns": 4}
	}`)
	b.Run("defaults", func(b *testing.B) {
		for b.Loop() {
			if _, err := Load[benchConfig](); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("defaults+lookup", func(b *testing.B) {
		for b.Loop() {
			if _, err := Load[benchConfig](Lookup("APP", benchEnv)); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("defaults+file+lookup", func(b *testing.B) {
		for b.Loop() {
			if _, err := Load[benchConfig](File(path, decodeJSON), Lookup("APP", benchEnv)); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkRedact(b *testing.B) {
	cfg, err := Load[benchConfig](Lookup("APP", benchEnv))
	if err != nil {
		b.Fatal(err)
	}
	b.Run("written", func(b *testing.B) {
		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		for b.Loop() {
			logger.Info("config", "config", Redact(&cfg))
		}
	})
	b.Run("filtered", func(b *testing.B) {
		logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelWarn}))
		for b.Loop() {
			logger.Info("config", "config", Redact(&cfg))
		}
	})
}

func BenchmarkLive(b *testing.B) {
	path := writeFile(b, "bench.json", `{"name": "bench", "workers": 16, "db": {"min_conns": 4}}`)
	live, err := Watch[benchConfig](Reload{Sources: []Source{File(path, decodeJSON), Lookup("APP", benchEnv)}})
	if err != nil {
		b.Fatal(err)
	}
	b.Run("Get", func(b *testing.B) {
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				if live.Get().Workers == 0 {
					b.Fatal("no configuration")
				}
			}
		})
	})
	b.Run("Reload/unchanged", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if err := live.Reload(); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// BenchmarkLiveRun measures one notification through Live.Run to the reload
// it causes, without a debounce and with one too short to matter.
func BenchmarkLiveRun(b *testing.B) {
	for _, bm := range []struct {
		name     string
		debounce time.Duration
	}{{"immediate", -1}, {"debounced", 1}} {
		b.Run(bm.name, func(b *testing.B) {
			ready, loaded := make(chan func(), 1), make(chan struct{}, 1)
			live, err := Watch[struct{ Name string }](Reload{
				Sources: []Source{func(any) error { loaded <- struct{}{}; return nil }},
				Triggers: []Trigger{func(ctx context.Context, notify func()) error {
					ready <- notify
					<-ctx.Done()
					return nil
				}},
				Debounce: bm.debounce,
			})
			if err != nil {
				b.Fatal(err)
			}
			<-loaded
			ctx, cancel := context.WithCancel(b.Context())
			done := make(chan error)
			go func() { done <- live.Run(ctx) }()
			notify := <-ready
			b.ReportAllocs()
			for b.Loop() {
				notify()
				<-loaded
			}
			cancel()
			if err := <-done; err != nil {
				b.Fatal(err)
			}
		})
	}
}
