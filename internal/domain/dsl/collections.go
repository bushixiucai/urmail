package dsl

import "github.com/bushixiucai/urmail/internal/domain/collections"

// CollectionInfoFrom 把已解析的集合声明转换为校验器使用的 CollectionInfo：
// 所有 schema 顶层字段可见，其中出现在 indexes[] 的字段标记为 Indexed。
func CollectionInfoFrom(c *collections.Collection) CollectionInfo {
	info := CollectionInfo{Fields: map[string]FieldInfo{}}
	if c == nil || c.Schema == nil || c.Schema.Root == nil {
		return info
	}
	indexed := make(map[string]bool, len(c.IndexedFields))
	for _, f := range c.IndexedFields {
		indexed[f] = true
	}
	for name, node := range c.Schema.Root.Props {
		info.Fields[name] = FieldInfo{Type: string(node.Kind), Indexed: indexed[name]}
	}
	return info
}
