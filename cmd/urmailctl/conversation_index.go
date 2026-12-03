package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/bushixiucai/urmail/internal/config"
	"github.com/bushixiucai/urmail/internal/conversationindex"
	"github.com/bushixiucai/urmail/internal/db"
)

func runConversationIndex(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("conversation-index requires status, stage, sync, enable, disable or prune")
	}
	f := flag.NewFlagSet("conversation-index", flag.ContinueOnError)
	tenant := f.Int64("tenant-id", 0, "tenant ID")
	mailbox := f.Int64("mailbox-id", 0, "mailbox ID")
	folder := f.String("folder", "", "exact Dovecot folder to enable or disable")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 || *tenant < 1 || *mailbox < 1 {
		return errors.New("positive tenant and mailbox IDs are required")
	}
	mode := args[0]
	switch mode {
	case "enable", "disable":
		if *folder == "" {
			return errors.New("folder is required")
		}
	case "stage", "sync", "status", "prune":
		if *folder != "" {
			return errors.New("unexpected folder option")
		}
	default:
		return errors.New("unknown conversation-index command")
	}
	if mode != "status" {
		held, err := backupWritersHeldChecked()
		if err != nil {
			return fmt.Errorf("cannot verify conversation index maintenance hold: %w", err)
		}
		if held {
			return errors.New("conversation index refused during backup, restore or upgrade hold")
		}
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	pool, err := db.OpenPlatform(ctx, cfg.DatabaseURLPlatform)
	if err != nil {
		return err
	}
	defer pool.Close()
	owner := conversationindex.Owner{TenantID: *tenant, MailboxID: *mailbox}
	if mode == "status" {
		plan, e := conversationindex.GetPlan(ctx, pool, owner)
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(plan)
	}
	if mode == "prune" {
		return conversationindex.Prune(ctx, pool, owner)
	}
	if mode == "enable" || mode == "disable" {
		return conversationindex.Enable(ctx, pool, owner, *folder, mode == "enable")
	}
	// The privileged collector supplies only selected headers and folder inventory.
	// Keep partial, concatenated, oversized or misdirected snapshots unpublished.
	const limit = 256 << 20
	reader := &io.LimitedReader{R: os.Stdin, N: limit + 1}
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if mode == "stage" {
		var batch conversationindex.StageBatch
		if err = decoder.Decode(&batch); err != nil {
			return err
		}
		var extra json.RawMessage
		if decoder.Decode(&extra) != io.EOF || reader.N == 0 || batch.Owner != owner {
			return errors.New("invalid checkpoint boundary or owner")
		}
		return conversationindex.Stage(ctx, pool, batch)
	}
	var snapshot conversationindex.Snapshot
	if err = decoder.Decode(&snapshot); err != nil {
		return fmt.Errorf("invalid conversation snapshot: %w", err)
	}
	var extra json.RawMessage
	if decoder.Decode(&extra) != io.EOF || reader.N == 0 || snapshot.Owner != owner {
		return errors.New("invalid conversation snapshot boundary or owner")
	}
	return conversationindex.Sync(ctx, pool, snapshot)
}
