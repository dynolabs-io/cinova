package telemetry

import (
	"context"
	"errors"
	stdlog "log"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"go.opentelemetry.io/otel/trace"
)

// TextLog tells whether a person wants to read the log: LOG_FORMAT=text.
func TextLog() bool {
	return os.Getenv("LOG_FORMAT") == "text"
}

// setUpLog makes every line one JSON object on standard output, also those of the libraries.
func setUpLog() {
	level, err := zerolog.ParseLevel(os.Getenv("LOG_LEVEL"))
	if err != nil || level == zerolog.NoLevel {
		level = zerolog.InfoLevel
	}
	zerolog.SetGlobalLevel(level)
	zerolog.ErrorMarshalFunc = func(err error) any {
		if err == nil {
			return nil
		}
		return Safe(err)
	}
	log.Logger = zerolog.New(os.Stdout)
	if TextLog() {
		log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stdout, TimeFormat: time.RFC3339})
	}
	log.Logger = log.With().Timestamp().Logger().Hook(traceID{}, canceled{})

	stdlog.SetFlags(0)
	stdlog.SetOutput(Library{})
	redis.SetLogger(Library{})
}

// traceID adds the trace of the context to a line that has one, see Event.Ctx.
type traceID struct{}

func (traceID) Run(e *zerolog.Event, _ zerolog.Level, _ string) {
	if span := trace.SpanContextFromContext(e.GetCtx()); span.IsValid() {
		e.Str("trace_id", span.TraceID().String())
	}
}

// canceled marks a warning or an error of a request whose person has left. One such line is no
// failure of ours, many mean that Cinova hangs. So they stay in the log, and an alarm on errors can
// tell them apart. Work that goes on after the request must log with its own context.
type canceled struct{}

func (canceled) Run(e *zerolog.Event, level zerolog.Level, _ string) {
	if level >= zerolog.WarnLevel && errors.Is(e.GetCtx().Err(), context.Canceled) {
		e.Bool("canceled", true)
	}
}

// Library is the logger for libraries that would print text: the standard logger, go-redis and
// Temporal.
type Library struct{}

func (Library) Write(line []byte) (int, error) {
	log.Warn().Msg(safeText(strings.TrimSpace(string(line))))
	return len(line), nil
}

func (Library) Printf(ctx context.Context, format string, args ...any) {
	log.Warn().Ctx(ctx).Msgf("redis: "+format, args...)
}

func (Library) Debug(msg string, pairs ...any) { log.Debug().Fields(pairs).Msg(msg) }
func (Library) Info(msg string, pairs ...any)  { log.Info().Fields(pairs).Msg(msg) }
func (Library) Warn(msg string, pairs ...any)  { log.Warn().Fields(pairs).Msg(msg) }
func (Library) Error(msg string, pairs ...any) { log.Error().Fields(pairs).Msg(msg) }

// unsafe names the parts of error texts that can quote what a person typed or a value of a SQL
// statement, or name a device.
var unsafe = []struct {
	part *regexp.Regexp
	put  string
}{
	{regexp.MustCompile(`(https?://[^\s"?]*)\?[^\s"]*`), `$1`},
	// PostgreSQL quotes the value when it does not fit its type (class 22), pgx when it cannot send it
	{regexp.MustCompile(`(?s)(ERROR|FATAL): .*\(SQLSTATE (22\w{3})\)`), `$1: a value was refused (SQLSTATE $2)`},
	{regexp.MustCompile(`(?s)unable to encode .*`), `unable to encode the value`},
	{regexp.MustCompile(`Expo(nent)?PushToken\[[^\]]*\]`), `the device`},
}

// Safe is the text of an error without its unsafe parts. Every error in the log goes through it.
func Safe(err error) string {
	return safeText(err.Error())
}

func safeText(text string) string {
	for _, u := range unsafe {
		text = u.part.ReplaceAllString(text, u.put)
	}
	return text
}
