package davfixture

import (
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
)

//go:embed testdata
var corpusFS embed.FS

// Sample 是语料里的一个样本（真实服务器 / 客户端风格的 iCalendar 或 vCard）。
type Sample struct {
	File   string   `json:"file"`
	Kind   string   `json:"kind"` // calendar | contacts
	Vendor string   `json:"vendor"`
	Tags   []string `json:"tags"`
	Note   string   `json:"note"`
	// Parseable：collab.ParseCalendar / ParseVCard 应能解析。
	Parseable bool `json:"parseable"`
	// Unpatchable：不应被属性级补丁器改写（含全部不可解析样本，以及结构上无法无损补丁的样本）。
	Unpatchable bool `json:"unpatchable"`
	// Raw 是样本原文。
	Raw []byte `json:"-"`
}

// Item 把样本转成可 Seed 的条目（资源名取文件名）。
func (s Sample) Item() Item { return Item{Key: s.File, Raw: append([]byte(nil), s.Raw...)} }

// HasTag 报告样本是否带某标签。
func (s Sample) HasTag(tag string) bool {
	for _, t := range s.Tags {
		if t == tag {
			return true
		}
	}
	return false
}

var (
	corpusOnce sync.Once
	corpus     []Sample
	corpusErr  error
)

// Corpus 返回全部语料样本（按文件名排序）；kind 为空返回两种集合。
func Corpus(kind string) ([]Sample, error) {
	corpusOnce.Do(func() {
		raw, err := corpusFS.ReadFile("testdata/manifest.json")
		if err != nil {
			corpusErr = err
			return
		}
		var m struct {
			Samples []Sample `json:"samples"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			corpusErr = err
			return
		}
		for i := range m.Samples {
			data, err := corpusFS.ReadFile("testdata/" + m.Samples[i].File)
			if err != nil {
				corpusErr = fmt.Errorf("sample %s: %w", m.Samples[i].File, err)
				return
			}
			m.Samples[i].Raw = data
		}
		sort.Slice(m.Samples, func(i, j int) bool { return m.Samples[i].File < m.Samples[j].File })
		corpus = m.Samples
	})
	if corpusErr != nil {
		return nil, corpusErr
	}
	var out []Sample
	for _, s := range corpus {
		if kind == "" || s.Kind == kind {
			s.Raw = append([]byte(nil), s.Raw...)
			out = append(out, s)
		}
	}
	return out, nil
}

// MustCorpus 同 Corpus，出错 panic（语料随包嵌入，出错即构建缺陷）。
func MustCorpus(kind string) []Sample {
	out, err := Corpus(kind)
	if err != nil {
		panic(err)
	}
	return out
}
