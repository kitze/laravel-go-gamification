# laravel-go-gamification

[![Go Reference](https://pkg.go.dev/badge/github.com/kitze/laravel-go-gamification.svg)](https://pkg.go.dev/github.com/kitze/laravel-go-gamification)
[![Go](https://img.shields.io/badge/Go-1.27+-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Sparks/XP/Levels gamification engine for Laravel for Go: 10-level curve, 29 point types, 50 badge evaluators, shop catalog, leaderboards, and atomic ledger.

Built for [Laravel for Go (`go.laravel.com`)](https://go.laravel.com).

## Installation

```bash
go get github.com/kitze/laravel-go-gamification
```

## Key Features

- Configurable XP/Sparks level curve with default 10-level progression and rolling window calculations.
- 29 built-in point types and 50 deterministic badge/achievement evaluators.
- Time-windowed leaderboards (`PeriodWindow`) and competition ranking helpers.
- Atomic ledger supporting idempotent awards, peer point gifts with daily safety limits, and shop redemptions.

## Quick Start

Register the package in your Laravel for Go `bootstrap/app.go`:

```go
package bootstrap

import (
	"github.com/kitze/laravel-go-gamification"
	laravel "go.laravel.com"
)

func Options() laravel.Options {
	return laravel.Options{
		Packages: []laravel.Package{
			gamification.New(),
		},
	}
}

// Retrieve inside any handler:
// engine := gamification.From(r)
```

## Verification

```bash
go vet ./...
go test -race -count=1 ./...
```

## License

MIT — see [LICENSE](LICENSE).
