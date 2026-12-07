module ayinos/resilience

go 1.25.0

require (
	ayinos/axis v0.0.0
	ayinos/feishu v0.0.0
	ayinos/lens v0.0.0
	ayinos/strata v0.0.0
	ayinos/vessel v0.0.0
	ayinos/web v0.0.0
	modernc.org/sqlite v1.52.0
)

require (
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/mattn/go-sqlite3 v1.14.22 // indirect
	github.com/ncruces/go-strftime v1.0.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/sys v0.42.0 // indirect
	modernc.org/libc v1.72.3 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
)

replace ayinos/axis => ../../packages/axis

replace ayinos/strata => ../../packages/strata

replace ayinos/lens => ../../packages/lens

replace ayinos/feishu => ../../adapters/feishu

replace ayinos/vessel => ../../packages/vessel

replace ayinos/web => ../../packages/web
