package jobs

import (
	"context"
	"fmt"

	"platrium/internal/auth/token"
)

type DeleteEndedFileTokensArgs struct{}

func (DeleteEndedFileTokensArgs) JobName() string { return "delete_ended_file_tokens" }

// DeleteEndedFileTokens removes file tokens that no longer work.
type DeleteEndedFileTokens struct{ Tokens *token.FileStore }

func (*DeleteEndedFileTokens) Description() string {
	return "Deletes the tokens for single files that have ended."
}

func (j *DeleteEndedFileTokens) Run(ctx context.Context, _ DeleteEndedFileTokensArgs) (string, error) {
	n, err := j.Tokens.DeleteEnded(ctx)
	return fmt.Sprintf("Tokens deleted: %d.", n), err
}
