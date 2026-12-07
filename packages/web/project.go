package web

import (
	"context"

	"ayinos/feishu"
	"ayinos/strata"
	"ayinos/vessel"
)

// ProjectSearch exposes only evidence IDs from the inbox's fixed project space.
// Archive paths, tools and user credentials never enter the group command.
func ProjectSearch(ctx context.Context, inbox *feishu.Inbox, ack feishu.ACK, archive *strata.Store) ([]string, error) {
	cmd, err := inbox.ProjectQuery(ctx, ack)
	if err != nil {
		return nil, err
	}
	records, err := archive.ProjectProjection(cmd.Space).Search(ctx, cmd.Query)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(records))
	for _, record := range records {
		ids = append(ids, record.Envelope.EventID)
	}
	return ids, nil
}

func ProjectReply(ctx context.Context, inbox *feishu.Inbox, ack feishu.ACK, archive *strata.Store, ids []string) ([]byte, error) {
	cmd, err := inbox.ProjectQuery(ctx, ack)
	if err != nil {
		return nil, err
	}
	if !cmd.ReplyReserved {
		return nil, feishu.ErrScope
	}
	return vessel.ProjectCard(ctx, archive, cmd.Space, ids)
}
