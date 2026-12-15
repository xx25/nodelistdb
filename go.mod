module github.com/nodelistdb

go 1.25.4

require (
	github.com/ClickHouse/clickhouse-go/v2 v2.40.1
	github.com/dgraph-io/badger/v4 v4.8.0
	github.com/fclairamb/ftpserverlib v0.32.1
	github.com/go-chi/chi/v5 v5.3.0
	github.com/go-sql-driver/mysql v1.9.3
	github.com/google/uuid v1.6.0
	github.com/lib/pq v1.10.9
	github.com/likexian/whois v1.15.7
	github.com/likexian/whois-parser v1.24.21
	github.com/mattn/go-sqlite3 v1.14.45
	github.com/mfkenney/go-serial/v2 v2.0.0
	github.com/rs/zerolog v1.34.0
	github.com/spf13/afero v1.15.0
	github.com/xx25/fidomail v0.1.6-0.20261214221830-22977cbf6bb7
	github.com/xx25/go-binkp v0.1.0
	github.com/xx25/go-emsi v0.1.0
	github.com/xx25/go-vmp v0.1.0
	github.com/xx25/go-zmodem v0.0.0-20261127134736-fa5e3f74f530
	golang.org/x/net v0.48.0
	golang.org/x/sync v0.19.0
	golang.org/x/text v0.32.0
	gopkg.in/natefinch/lumberjack.v2 v2.2.1
	gopkg.in/yaml.v3 v3.0.1
)

replace github.com/mfkenney/go-serial/v2 => github.com/xx25/go-serial/v2 v2.0.0-20260621135723-af8dce8aa671

require (
	filippo.io/edwards25519 v1.1.0 // indirect
	github.com/ClickHouse/ch-go v0.67.0 // indirect
	github.com/andybalholm/brotli v1.2.0 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/creack/goselect v0.1.2 // indirect
	github.com/dgraph-io/ristretto/v2 v2.2.0 // indirect
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/go-faster/city v1.0.1 // indirect
	github.com/go-faster/errors v0.7.1 // indirect
	github.com/go-logr/logr v1.4.3 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/google/flatbuffers v25.2.10+incompatible // indirect
	github.com/klauspost/compress v1.18.0 // indirect
	github.com/likexian/gokit v0.25.16 // indirect
	github.com/mattn/go-colorable v0.1.14 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/paulmach/orb v0.11.1 // indirect
	github.com/pierrec/lz4/v4 v4.1.22 // indirect
	github.com/segmentio/asm v1.2.0 // indirect
	github.com/shopspring/decimal v1.4.0 // indirect
	go.opentelemetry.io/auto/sdk v1.1.0 // indirect
	go.opentelemetry.io/otel v1.37.0 // indirect
	go.opentelemetry.io/otel/metric v1.37.0 // indirect
	go.opentelemetry.io/otel/trace v1.37.0 // indirect
	go.uber.org/multierr v1.11.0 // indirect
	golang.org/x/sys v0.46.0 // indirect
	google.golang.org/protobuf v1.36.6 // indirect
)
