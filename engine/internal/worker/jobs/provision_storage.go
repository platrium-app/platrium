package jobs

import (
	"context"

	"platrium/internal/infra/storage"
)

// ProvisionStorage sets a storage backend up. Which steps that takes is up to the type
// of the backend, and how far they are is saved after each of them.
type ProvisionStorage struct{ Backends *storage.Backends }

func (*ProvisionStorage) Description() string { return "Sets up and removes storage backends." }

func (j *ProvisionStorage) Run(ctx context.Context, args storage.ProvisionArgs) (string, error) {
	return "", j.Backends.Provision(ctx, args.Backend)
}
