package handlers

import (
	"bytes"
	"context"
	"encoding/json"

	dc "github.com/bushixiucai/urmail/internal/domain/collections"
	collectionsvc "github.com/bushixiucai/urmail/internal/services/integration/collections"
)

// collectionsBridge 把桥接 op 映射到集合服务。载荷字段与 core:collections@1 一致（严格解码）。
// 授权（scope / 启用范围 / 激活 / 确认）已在 WorkspaceBridgeHandler 完成；可见性与配额由 RLS 和服务层兜底。
type collectionsBridge struct{ svc *collectionsvc.Service }

func decodeBridgeCollectionPayload(raw json.RawMessage, dst any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = json.RawMessage(`{}`)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return dc.NewError(dc.CodeInvalidRequest, "payload is not valid for this op")
	}
	if dec.More() {
		return dc.NewError(dc.CodeInvalidRequest, "trailing data in payload")
	}
	return nil
}

// Call implements bridgeCollections.
func (b collectionsBridge) Call(ctx context.Context, c collectionsvc.Caller, op, requestID string, payload json.RawMessage) (any, error) {
	switch op {
	case "describe":
		infos, err := b.svc.Describe(ctx, c)
		if err != nil {
			return nil, err
		}
		return map[string]any{"collections": infos}, nil
	case "get":
		var req struct {
			Collection string `json:"collection"`
			ID         string `json:"id"`
		}
		if err := decodeBridgeCollectionPayload(payload, &req); err != nil {
			return nil, err
		}
		return b.svc.Get(ctx, c, req.Collection, req.ID)
	case "query":
		var req struct {
			Collection string `json:"collection"`
			dc.QuerySpec
		}
		if err := decodeBridgeCollectionPayload(payload, &req); err != nil {
			return nil, err
		}
		return b.svc.Query(ctx, c, req.Collection, req.QuerySpec)
	case "count":
		var req struct {
			Collection string          `json:"collection"`
			Filter     []dc.FilterSpec `json:"filter,omitempty"`
		}
		if err := decodeBridgeCollectionPayload(payload, &req); err != nil {
			return nil, err
		}
		n, err := b.svc.Count(ctx, c, req.Collection, req.Filter)
		if err != nil {
			return nil, err
		}
		return map[string]any{"count": n}, nil
	case "aggregate":
		var req struct {
			Collection string `json:"collection"`
			dc.AggregateSpec
		}
		if err := decodeBridgeCollectionPayload(payload, &req); err != nil {
			return nil, err
		}
		return b.svc.Aggregate(ctx, c, req.Collection, req.AggregateSpec)
	case "insert":
		var req struct {
			Collection string               `json:"collection"`
			Data       json.RawMessage      `json:"data"`
			Visibility dc.Visibility        `json:"visibility,omitempty"`
			Scope      *collectionsvc.Scope `json:"scope,omitempty"`
		}
		if err := decodeBridgeCollectionPayload(payload, &req); err != nil {
			return nil, err
		}
		return b.svc.Insert(ctx, c, collectionsvc.InsertInput{
			RequestID: requestID, Collection: req.Collection, Data: req.Data, Visibility: req.Visibility, Scope: req.Scope,
		})
	case "update":
		var req struct {
			Collection string          `json:"collection"`
			ID         string          `json:"id"`
			Data       json.RawMessage `json:"data"`
			Merge      bool            `json:"merge,omitempty"`
			IfVersion  *int            `json:"if_version,omitempty"`
		}
		if err := decodeBridgeCollectionPayload(payload, &req); err != nil {
			return nil, err
		}
		return b.svc.Update(ctx, c, collectionsvc.UpdateInput{
			RequestID: requestID, Collection: req.Collection, ID: req.ID, Data: req.Data, Merge: req.Merge, IfVersion: req.IfVersion,
		})
	case "delete":
		var req struct {
			Collection string `json:"collection"`
			ID         string `json:"id"`
			IfVersion  *int   `json:"if_version,omitempty"`
		}
		if err := decodeBridgeCollectionPayload(payload, &req); err != nil {
			return nil, err
		}
		rec, err := b.svc.Delete(ctx, c, collectionsvc.DeleteInput{
			RequestID: requestID, Collection: req.Collection, ID: req.ID, IfVersion: req.IfVersion,
		})
		if err != nil {
			return nil, err
		}
		// 与 host_call 一致：delete 只回传确认信息。
		return map[string]any{"id": rec.ID, "collection": rec.Collection, "version": rec.Version, "deleted": true, "replayed": rec.Replayed}, nil
	}
	return nil, dc.NewError(dc.CodeInvalidRequest, "unknown op")
}
