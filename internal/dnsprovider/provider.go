// Package dnsprovider defines the pluggable DNS provider interface used by the
// arca-fabric DNS outbox reconciler and its built-in providers.
package dnsprovider

import (
	"context"

	"github.com/akam1o/arca-fabric/internal/dnsclient"
)

var (
	ErrNotFound = dnsclient.ErrNotFound
	ErrConflict = dnsclient.ErrConflict
)

type Capabilities struct {
	PTR               bool `json:"ptr"`
	CreateZone        bool `json:"create_zone"`
	DeleteZone        bool `json:"delete_zone"`
	OwnershipMetadata bool `json:"ownership_metadata"`
}

type Record struct {
	ID    string
	Name  string
	Type  string
	TTL   uint32
	Value string
}

type Zone struct {
	Name    string
	Token   string
	Records []Record
}

type Provider interface {
	Name() string
	Type() string
	Capabilities() Capabilities
	GetZone(ctx context.Context, zone string) (*Zone, error)
	CreateZone(ctx context.Context, zone string, records []Record) error
	ApplyRecords(ctx context.Context, zone string, current *Zone, upsert []Record, remove []Record) error
	DeleteZone(ctx context.Context, zone string, current *Zone) error
}
