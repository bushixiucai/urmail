package syncpatch

// vCard（3.0 / 4.0）属性级补丁（设计 §15.1 的补丁原则 + §16 通讯录特有规则；附录 C·T7）。
//
// 原则：
//   - 只改「本地模型相对基线变化了的字段」对应的属性行，其余字节（折行、行尾、分组属性 itemN.*、X- 属性、
//     未知属性、PHOTO 的 base64 折行、PRODID / UID / CATEGORIES …）逐字节保留；
//   - 多值属性（EMAIL / TEL / ADR）「整组替换、按值匹配保留参数」：值相同的条目保留原行（参数不动，仅标签变化时改参数），
//     值被编辑的条目沿用原行的参数，新增的条目新写，删除的条目连同其 X-AB* 伴随行一并删除；
//   - VcardExtra 只作本地扩展显示，永不回写；上游未知属性由基线保留；
//   - 所有写入的值统一转义，拒绝 CR / LF 之外的控制字符（换行只能以 \n 表达，绝不会变成新的属性行：威胁 T9）；
//   - 输出必须自检：重新扫描并经 collab.ParseVCard 得到的模型与本地模型逐字段一致，否则按不可补丁处理（宁可锁只读，不写坏上游）。

import (
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/bushixiucai/urmail/internal/domain/collab"
	"github.com/bushixiucai/urmail/internal/services/workspace/sync/synctypes"
)

type vcardPatcher struct{}

// NewVCardPatcher 返回通讯录（vCard）补丁器。引擎通常经 New(salt) 取得日历 + 通讯录的组合补丁器。
func NewVCardPatcher() synctypes.Patcher { return vcardPatcher{} }

var _ synctypes.Patcher = vcardPatcher{}

// Classify 对通讯录恒为 personal；分组条目 → LockReason=GROUP，其余无法补丁的条目 → UNPATCHABLE。
// 无法扫描的原文返回错误（引擎按 UNPATCHABLE 处理）。
func (vcardPatcher) Classify(kind synctypes.Kind, raw []byte, _ []string) (synctypes.Classification, error) {
	if kind != synctypes.KindContacts {
		return synctypes.Classification{}, errUnpatchable("kind")
	}
	c, err := parseVCard(raw)
	if err != nil {
		return synctypes.Classification{}, err
	}
	cl := synctypes.Classification{Class: "personal"}
	switch c.patchable() {
	case "":
	case whyGroup:
		cl.LockReason = "GROUP"
	default:
		cl.LockReason = "UNPATCHABLE"
	}
	return cl, nil
}

func (vcardPatcher) Split(synctypes.SplitInput) (synctypes.SplitOutput, error) {
	return synctypes.SplitOutput{}, errUnpatchable("kind")
}

func (vcardPatcher) ParseScheduleStatus([]byte) map[[32]byte]string { return map[[32]byte]string{} }

// model 经 collab.ParseVCard 取得名片的本地模型（与引擎 / 本地行使用同一解析，4.0 先换成 3.0 版本头）。
func (c *vcard) model() (collab.Contact, error) {
	m, err := collab.ParseVCard(string(c.withVersion3()))
	if err != nil {
		return collab.Contact{}, errUnpatchable("base-unparseable")
	}
	return m, nil
}

// 字段名（Diff.Fields 的稳定集合，通讯录部分）。
const (
	fDisplayName = "display_name"
	fName        = "name"
	fEmails      = "emails"
	fPhones      = "phones"
	fOrg         = "organization"
	fTitle       = "job_title"
	fAddresses   = "addresses"
	fBirthday    = "birthday"
	fPhoto       = "photo"
	fNote        = "note"
)

func sameList[T any](a, b []T) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

// diffContact 返回两个规范化模型之间不同的字段（VcardExtra 不参与：永不回写）。
func diffContact(base, local collab.Contact) []string {
	var f []string
	if base.DisplayName != local.DisplayName {
		f = append(f, fDisplayName)
	}
	if base.GivenName != local.GivenName || base.FamilyName != local.FamilyName {
		f = append(f, fName)
	}
	if !sameList(base.Emails, local.Emails) {
		f = append(f, fEmails)
	}
	if !sameList(base.Phones, local.Phones) {
		f = append(f, fPhones)
	}
	if base.Organization != local.Organization || base.Department != local.Department {
		f = append(f, fOrg)
	}
	if base.JobTitle != local.JobTitle {
		f = append(f, fTitle)
	}
	if !sameList(base.Addresses, local.Addresses) {
		f = append(f, fAddresses)
	}
	if base.Birthday != local.Birthday {
		f = append(f, fBirthday)
	}
	if base.Photo != local.Photo {
		f = append(f, fPhoto)
	}
	if base.Note != local.Note {
		f = append(f, fNote)
	}
	return f
}

// Patch 对基线原文做属性级补丁；无法无损补丁返回 ErrUnpatchable。
func (vcardPatcher) Patch(in synctypes.PatchInput) (synctypes.PatchOutput, error) {
	if in.Kind != synctypes.KindContacts {
		return synctypes.PatchOutput{}, errUnpatchable("kind")
	}
	if in.LocalContact == nil {
		return synctypes.PatchOutput{}, errUnpatchable("no-local-contact")
	}
	c, err := parseVCard(in.BaseRaw)
	if err != nil {
		return synctypes.PatchOutput{}, errUnpatchable("malformed")
	}
	if why := c.patchable(); why != "" {
		return synctypes.PatchOutput{}, errUnpatchable(why)
	}
	// 基线模型一律由原文重新推导（单一事实来源）；引擎传入的 BaseContact 仅作参考，不信任其与原文一致。
	base, err := c.model()
	if err != nil {
		return synctypes.PatchOutput{}, err
	}
	local, err := collab.NormalizeContact(*in.LocalContact)
	if err != nil {
		return synctypes.PatchOutput{}, errUnpatchable("local-invalid")
	}
	local.Note = normalizeNewlines(local.Note) // 文本里的换行只能以 \n 表达；基线模型里的换行同样是 \n
	fields := diffContact(base, local)
	if len(fields) == 0 {
		return synctypes.PatchOutput{Raw: append([]byte(nil), in.BaseRaw...), Diff: synctypes.Diff{NoChange: true}}, nil
	}
	b := &vbuilder{c: c, ed: newEditor(c.d), removed: map[int]bool{}}
	for _, f := range fields {
		if err := b.apply(f, local); err != nil {
			return synctypes.PatchOutput{}, err
		}
	}
	b.touchRev(in.Now)
	out := b.ed.render()
	if len(out) > maxVCardBytes {
		return synctypes.PatchOutput{}, errUnpatchable(whyTooLarge)
	}
	if err := verifyVCard(out, local); err != nil {
		return synctypes.PatchOutput{}, err
	}
	return synctypes.PatchOutput{Raw: out, Diff: synctypes.Diff{Fields: fields}}, nil
}

// verifyVCard 自检：输出必须仍是可补丁的单张名片，且经 collab.ParseVCard 得到的模型与本地模型一致。
func verifyVCard(out []byte, local collab.Contact) error {
	c, err := parseVCard(out)
	if err != nil {
		return errUnpatchable("verify-structure")
	}
	if why := c.patchable(); why != "" {
		return errUnpatchable("verify-" + why)
	}
	got, err := c.model()
	if err != nil {
		return errUnpatchable("verify-parse")
	}
	got.VcardExtra, local.VcardExtra = nil, nil
	if !reflect.DeepEqual(got, local) {
		return errUnpatchable("verify-mismatch")
	}
	return nil
}

// ---- 构造器 ----

type vbuilder struct {
	c       *vcard
	ed      *editor
	removed map[int]bool
}

func (b *vbuilder) apply(field string, l collab.Contact) error {
	switch field {
	case fDisplayName:
		return b.setSingle("FN", l.DisplayName)
	case fName:
		return b.setName(l.GivenName, l.FamilyName)
	case fEmails:
		return b.patchMulti("EMAIL", emailEntries(l.Emails))
	case fPhones:
		return b.patchMulti("TEL", phoneEntries(l.Phones))
	case fOrg:
		return b.setOrg(l.Organization, l.Department)
	case fTitle:
		return b.setSingle("TITLE", l.JobTitle)
	case fAddresses:
		return b.patchMulti("ADR", addressEntries(l.Addresses))
	case fBirthday:
		return b.setSingle("BDAY", l.Birthday)
	case fPhoto:
		return b.setPhoto(l.Photo)
	case fNote:
		return b.setSingle("NOTE", l.Note)
	}
	return nil
}

func (b *vbuilder) add(text string) { b.ed.insertBefore(b.c.end, text) }

// removeProp 删除一条属性；若它所在的分组里其余属性都已删除或只剩 X-AB* 伴随行（itemN.X-ABLabel 之类），一并删除伴随行。
func (b *vbuilder) removeProp(p vprop) {
	b.ed.remove(p.idx)
	b.removed[p.idx] = true
	if p.group == "" {
		return
	}
	var companions []vprop
	for _, q := range b.c.props {
		if !strings.EqualFold(q.group, p.group) || b.removed[q.idx] {
			continue
		}
		if !strings.HasPrefix(q.name, "X-AB") {
			return // 分组里还有别的主属性：伴随行不动
		}
		companions = append(companions, q)
	}
	for _, q := range companions {
		b.ed.remove(q.idx)
		b.removed[q.idx] = true
	}
}

// setSingle 写单值文本属性：空值 ⇒ 删除全部同名行；否则改写最后一行（collab.ParseVCard 取最后一行）的值，保留其分组与参数。
func (b *vbuilder) setSingle(name, val string) error {
	if val == "" {
		for _, p := range b.c.named(name) {
			b.removeProp(p)
		}
		return nil
	}
	esc, err := escapeText(val)
	if err != nil {
		return err
	}
	if p, ok := b.c.last(name); ok {
		b.ed.replace(p.idx, p.head+":"+esc)
		return nil
	}
	b.add(name + ":" + esc)
	return nil
}

// splitStructured 按未转义的 ';' 切分结构化值（N / ORG / ADR）。
func splitStructured(v string) []string {
	var out []string
	start := 0
	esc := false
	for i := 0; i < len(v); i++ {
		switch {
		case esc:
			esc = false
		case v[i] == '\\':
			esc = true
		case v[i] == ';':
			out = append(out, v[start:i])
			start = i + 1
		}
	}
	return append(out, v[start:])
}

// setName 改写 N 的前两个分量（姓、名），其余分量（附加名 / 前缀 / 后缀）原样保留。
func (b *vbuilder) setName(given, family string) error {
	fam, err := escapeText(family)
	if err != nil {
		return err
	}
	giv, err := escapeText(given)
	if err != nil {
		return err
	}
	p, ok := b.c.last("N")
	if !ok {
		b.add("N:" + fam + ";" + giv + ";;;")
		return nil
	}
	comps := splitStructured(p.value)
	for len(comps) < 2 {
		comps = append(comps, "")
	}
	comps[0], comps[1] = fam, giv
	b.ed.replace(p.idx, p.head+":"+strings.Join(comps, ";"))
	return nil
}

// setOrg 改写 ORG 的前两个分量（单位、部门），其余分量原样保留。
func (b *vbuilder) setOrg(org, dept string) error {
	if org == "" && dept == "" {
		for _, p := range b.c.named("ORG") {
			b.removeProp(p)
		}
		return nil
	}
	o, err := escapeText(org)
	if err != nil {
		return err
	}
	d, err := escapeText(dept)
	if err != nil {
		return err
	}
	p, ok := b.c.last("ORG")
	if !ok {
		v := o
		if d != "" {
			v += ";" + d
		}
		b.add("ORG:" + v)
		return nil
	}
	comps := splitStructured(p.value)
	for len(comps) < 2 {
		comps = append(comps, "")
	}
	comps[0], comps[1] = o, d
	if len(comps) == 2 && d == "" {
		comps = comps[:1]
	}
	b.ed.replace(p.idx, p.head+":"+strings.Join(comps, ";"))
	return nil
}

// setPhoto 写 PHOTO：空 ⇒ 删除全部；否则改写第一行（其余删除），3.0 用 ENCODING=b，4.0 用 data: URI。
func (b *vbuilder) setPhoto(photo string) error {
	photos := b.c.named("PHOTO")
	if photo == "" {
		for _, p := range photos {
			b.removeProp(p)
		}
		return nil
	}
	sub, payload, ok := splitDataURI(photo)
	if !ok {
		return errUnpatchable("photo-form")
	}
	prefix := ""
	if len(photos) > 0 && photos[0].group != "" {
		prefix = photos[0].group + "."
	}
	var line string
	if b.c.version == "4.0" {
		line = prefix + "PHOTO:data:image/" + sub + ";base64," + payload
	} else {
		line = prefix + "PHOTO;ENCODING=b;TYPE=" + strings.ToUpper(sub) + ":" + payload
	}
	if len(photos) == 0 {
		b.add(line)
		return nil
	}
	b.ed.replace(photos[0].idx, line)
	for _, p := range photos[1:] {
		b.removeProp(p)
	}
	return nil
}

// splitDataURI 拆 data:image/<sub>;base64,<payload>（本地模型里的 Photo 已由 collab 规范化，这里只做形态防御）。
func splitDataURI(photo string) (sub, payload string, ok bool) {
	const pre = "data:image/"
	if !strings.HasPrefix(photo, pre) {
		return "", "", false
	}
	rest := photo[len(pre):]
	i := strings.Index(rest, ";base64,")
	if i <= 0 {
		return "", "", false
	}
	sub, payload = rest[:i], rest[i+len(";base64,"):]
	switch sub {
	case "png", "jpeg", "webp", "gif":
	default:
		return "", "", false
	}
	if payload == "" {
		return "", "", false
	}
	for j := 0; j < len(payload); j++ {
		c := payload[j]
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '+' && c != '/' && c != '=' {
			return "", "", false
		}
	}
	return sub, payload, true
}

// touchRev 在名片已有 REV 时把它更新为 now（保留其参数与分组）；没有 REV 的名片不凭空添加。
func (b *vbuilder) touchRev(now time.Time) {
	if now.IsZero() {
		return
	}
	if p, ok := b.c.last("REV"); ok && !b.removed[p.idx] {
		b.ed.replace(p.idx, p.head+":"+stampUTC(now))
	}
}

// ---- 多值属性 ----

// mEntry 是一个多值属性条目的比较视图。
type mEntry struct {
	key   string // 值的比较键
	label string
	text  string // EMAIL / TEL 的值
	adr   collab.Address
}

func emailEntries(in []collab.Email) []mEntry {
	out := make([]mEntry, 0, len(in))
	for _, e := range in {
		out = append(out, mEntry{key: e.Address, label: e.Label, text: e.Address})
	}
	return out
}

func phoneEntries(in []collab.Phone) []mEntry {
	out := make([]mEntry, 0, len(in))
	for _, p := range in {
		out = append(out, mEntry{key: p.Number, label: p.Label, text: p.Number})
	}
	return out
}

func addressEntries(in []collab.Address) []mEntry {
	out := make([]mEntry, 0, len(in))
	for _, a := range in {
		out = append(out, mEntry{key: adrKey(a), label: a.Label, adr: a})
	}
	return out
}

func adrKey(a collab.Address) string {
	return fmt.Sprintf("%q|%q|%q|%q|%q", a.Street, a.City, a.Region, a.PostalCode, a.Country)
}

// value 渲染条目的值（已转义）。
func (e mEntry) value(prop string) (string, error) {
	if prop != "ADR" {
		return escapeText(e.text)
	}
	parts := []string{"", "", e.adr.Street, e.adr.City, e.adr.Region, e.adr.PostalCode, e.adr.Country}
	for i := 2; i < len(parts); i++ {
		s, err := escapeText(parts[i])
		if err != nil {
			return "", err
		}
		parts[i] = s
	}
	return strings.Join(parts, ";"), nil
}

// lineEntry 取一行现有属性对应的条目（经 collab.ParseVCard 的一张只含该行的合成名片，语义与模型完全一致）。
// 无法对应到条目（例如全空的 ADR 被规范化丢弃）返回 false：该行保持原样，永不删除。
func (c *vcard) lineEntry(p vprop, prop string) (mEntry, bool) {
	text := "BEGIN:VCARD\nVERSION:3.0\nFN:x\n" + c.d.lines[p.idx].text + "\nEND:VCARD\n"
	ct, err := collab.ParseVCard(text)
	if err != nil {
		return mEntry{}, false
	}
	switch prop {
	case "EMAIL":
		if len(ct.Emails) == 1 {
			return mEntry{key: ct.Emails[0].Address, label: ct.Emails[0].Label}, true
		}
	case "TEL":
		if len(ct.Phones) == 1 {
			return mEntry{key: ct.Phones[0].Number, label: ct.Phones[0].Label}, true
		}
	case "ADR":
		if len(ct.Addresses) == 1 {
			return mEntry{key: adrKey(ct.Addresses[0]), label: ct.Addresses[0].Label}, true
		}
	}
	return mEntry{}, false
}

type exLine struct {
	p    vprop
	e    mEntry
	used bool
}

// patchMulti 对一个多值属性做「整组替换、按值匹配保留参数」。
func (b *vbuilder) patchMulti(prop string, local []mEntry) error {
	var exs []*exLine
	for _, p := range b.c.named(prop) {
		if e, ok := b.c.lineEntry(p, prop); ok {
			exs = append(exs, &exLine{p: p, e: e})
		}
	}
	matched := make([]*exLine, len(local))
	for i, le := range local {
		for _, x := range exs {
			if !x.used && x.e.key == le.key {
				x.used, matched[i] = true, x
				break
			}
		}
	}
	// 值被编辑的条目：按出现顺序与未匹配的旧行配对，沿用旧行的分组与参数。
	var free []*exLine
	for _, x := range exs {
		if !x.used {
			free = append(free, x)
		}
	}
	paired := make([]*exLine, len(local))
	fi := 0
	for i := range local {
		if matched[i] == nil && fi < len(free) {
			free[fi].used, paired[i] = true, free[fi]
			fi++
		}
	}
	// 就地改写只在「最终文件顺序 == 本地顺序」时成立：新增行只能追加到末尾，所以一旦出现过新增，其后的条目就不能再有旧行；
	// 否则（重排序，或「删一个 + 增一个」被误配成编辑）改为把受影响的行按本地顺序整体搬到末尾（保留各自的分组与参数）。
	inPlace, lastIdx, sawAdd := true, -1, false
	for i := range local {
		x := matched[i]
		if x == nil {
			x = paired[i]
		}
		switch {
		case x == nil:
			sawAdd = true
		case sawAdd || x.p.idx < lastIdx:
			inPlace = false
		default:
			lastIdx = x.p.idx
		}
	}
	for i, le := range local {
		x := matched[i]
		edited := false
		if x == nil {
			x, edited = paired[i], true
		}
		if x == nil {
			line, err := newMultiLine(prop, le, b.c.version)
			if err != nil {
				return err
			}
			b.add(line)
			continue
		}
		head, value := x.p.head, x.p.value
		if x.e.label != le.label {
			head = relabel(x.p, le.label, prop)
		}
		if edited {
			v, err := le.value(prop)
			if err != nil {
				return err
			}
			value = v
		}
		changed := edited || x.e.label != le.label
		switch {
		case inPlace && !changed:
			// 值与标签都未变：原行字节不动
		case inPlace:
			b.ed.replace(x.p.idx, head+":"+value)
		default:
			b.ed.remove(x.p.idx) // 不走 removeProp：分组里的 X-AB* 伴随行跟着新行继续有效
			b.add(head + ":" + value)
		}
	}
	for _, x := range exs {
		if !x.used {
			b.removeProp(x.p)
		}
	}
	return nil
}

var labelTypeTokens = map[string]bool{"home": true, "work": true, "cell": true, "mobile": true}

// typeTokenFor 返回标签对应的标准 TYPE 记号（home / work / cell），没有则空。
func typeTokenFor(prop, label string) string {
	switch l := strings.ToLower(label); l {
	case "home", "work":
		return strings.ToUpper(l)
	case "cell", "mobile":
		if prop == "TEL" {
			return "CELL"
		}
	}
	return ""
}

// relabel 返回把标签改成 label 后的新 head（[group.]NAME[;params]）：去掉旧的 X-URMAIL-LABEL 与表示标签的 TYPE 记号，
// 其余参数（PREF、VALUE、type=INTERNET …）原样保留，再按需补上新标签。
func relabel(p vprop, label, prop string) string {
	nameWG := p.head
	if i := strings.IndexByte(nameWG, ';'); i >= 0 {
		nameWG = nameWG[:i]
	}
	var out []param
	for _, pr := range splitParams(p.params) {
		switch pr.name {
		case "X-URMAIL-LABEL":
			continue
		case "TYPE":
			raw := strings.Trim(pr.value, "\"")
			var keep []string
			for _, t := range strings.Split(raw, ",") {
				if !labelTypeTokens[strings.ToLower(strings.TrimSpace(t))] {
					keep = append(keep, t)
				}
			}
			if len(keep) == 0 {
				continue
			}
			v := strings.Join(keep, ",")
			if strings.HasPrefix(pr.value, "\"") {
				v = "\"" + v + "\""
			}
			out = append(out, param{name: "TYPE", value: v})
			continue
		}
		out = append(out, pr)
	}
	if label != "" {
		if tok := typeTokenFor(prop, label); tok != "" {
			out = append(out, param{name: "TYPE", value: tok})
		}
		out = append(out, param{name: "X-URMAIL-LABEL", value: url.QueryEscape(label)})
	}
	if len(out) == 0 {
		return nameWG
	}
	return nameWG + ";" + joinParams(out)
}

// newMultiLine 渲染一条新的多值属性行（形态与 collab.VCard 一致；4.0 不写 TYPE=INTERNET）。
func newMultiLine(prop string, e mEntry, ver string) (string, error) {
	v, err := e.value(prop)
	if err != nil {
		return "", err
	}
	var ps []string
	var types []string
	if prop == "EMAIL" && ver != "4.0" {
		types = append(types, "INTERNET")
	}
	if tok := typeTokenFor(prop, e.label); tok != "" {
		types = append(types, tok)
	}
	if len(types) > 0 {
		ps = append(ps, "TYPE="+strings.Join(types, ","))
	}
	if e.label != "" {
		ps = append(ps, "X-URMAIL-LABEL="+url.QueryEscape(e.label))
	}
	head := prop
	if len(ps) > 0 {
		head += ";" + strings.Join(ps, ";")
	}
	return head + ":" + v, nil
}

// ---- 新建 ----

// New 为本地新建的联系人生成一张全新的名片：默认 3.0（in.VCardVer=="4.0" 时为 4.0）；
// UID 取调用方给的独立随机值（非法 / 空则自行生成）；不写 VcardExtra。
func (vcardPatcher) New(in synctypes.NewInput) (synctypes.PatchOutput, error) {
	if in.Kind != synctypes.KindContacts || in.Contact == nil {
		return synctypes.PatchOutput{}, errUnpatchable("kind")
	}
	norm, err := collab.NormalizeContact(*in.Contact)
	if err != nil {
		return synctypes.PatchOutput{}, errUnpatchable("local-invalid")
	}
	norm.Note = normalizeNewlines(norm.Note)
	ver := "3.0"
	if in.VCardVer == "4.0" {
		ver = "4.0"
	}
	uid := in.UID
	if !validUID(uid) || strings.ContainsAny(uid, "\\") {
		uid = strings.TrimSuffix(randomUID(), "@urmail")
	}
	escUID, err := escapeText(uid)
	if err != nil {
		return synctypes.PatchOutput{}, err
	}
	var lines []string
	lines = append(lines, "BEGIN:VCARD", "VERSION:"+ver, "UID:"+escUID)
	fn, err := escapeText(norm.DisplayName)
	if err != nil {
		return synctypes.PatchOutput{}, err
	}
	fam, err := escapeText(norm.FamilyName)
	if err != nil {
		return synctypes.PatchOutput{}, err
	}
	giv, err := escapeText(norm.GivenName)
	if err != nil {
		return synctypes.PatchOutput{}, err
	}
	lines = append(lines, "FN:"+fn, "N:"+fam+";"+giv+";;;")
	for _, e := range emailEntries(norm.Emails) {
		l, err := newMultiLine("EMAIL", e, ver)
		if err != nil {
			return synctypes.PatchOutput{}, err
		}
		lines = append(lines, l)
	}
	for _, e := range phoneEntries(norm.Phones) {
		l, err := newMultiLine("TEL", e, ver)
		if err != nil {
			return synctypes.PatchOutput{}, err
		}
		lines = append(lines, l)
	}
	if norm.Organization != "" || norm.Department != "" {
		o, err := escapeText(norm.Organization)
		if err != nil {
			return synctypes.PatchOutput{}, err
		}
		v := o
		if norm.Department != "" {
			d, err := escapeText(norm.Department)
			if err != nil {
				return synctypes.PatchOutput{}, err
			}
			v += ";" + d
		}
		lines = append(lines, "ORG:"+v)
	}
	if norm.JobTitle != "" {
		t, err := escapeText(norm.JobTitle)
		if err != nil {
			return synctypes.PatchOutput{}, err
		}
		lines = append(lines, "TITLE:"+t)
	}
	for _, e := range addressEntries(norm.Addresses) {
		l, err := newMultiLine("ADR", e, ver)
		if err != nil {
			return synctypes.PatchOutput{}, err
		}
		lines = append(lines, l)
	}
	if norm.Birthday != "" {
		v, err := escapeText(norm.Birthday)
		if err != nil {
			return synctypes.PatchOutput{}, err
		}
		lines = append(lines, "BDAY:"+v)
	}
	if norm.Photo != "" {
		sub, payload, ok := splitDataURI(norm.Photo)
		if !ok {
			return synctypes.PatchOutput{}, errUnpatchable("photo-form")
		}
		if ver == "4.0" {
			lines = append(lines, "PHOTO:data:image/"+sub+";base64,"+payload)
		} else {
			lines = append(lines, "PHOTO;ENCODING=b;TYPE="+strings.ToUpper(sub)+":"+payload)
		}
	}
	if norm.Note != "" {
		n, err := escapeText(norm.Note)
		if err != nil {
			return synctypes.PatchOutput{}, err
		}
		lines = append(lines, "NOTE:"+n)
	}
	if !in.Now.IsZero() {
		lines = append(lines, "REV:"+stampUTC(in.Now))
	}
	lines = append(lines, "END:VCARD")
	var sb strings.Builder
	for _, l := range lines {
		sb.WriteString(foldLogical(l, "\r\n"))
	}
	out := []byte(sb.String())
	if len(out) > maxVCardBytes {
		return synctypes.PatchOutput{}, errUnpatchable(whyTooLarge)
	}
	if err := verifyVCard(out, norm); err != nil {
		return synctypes.PatchOutput{}, err
	}
	return synctypes.PatchOutput{Raw: out, Diff: synctypes.Diff{Fields: newFields(norm)}}, nil
}

func newFields(c collab.Contact) []string {
	f := []string{fDisplayName, fName}
	if len(c.Emails) > 0 {
		f = append(f, fEmails)
	}
	if len(c.Phones) > 0 {
		f = append(f, fPhones)
	}
	if c.Organization != "" || c.Department != "" {
		f = append(f, fOrg)
	}
	if c.JobTitle != "" {
		f = append(f, fTitle)
	}
	if len(c.Addresses) > 0 {
		f = append(f, fAddresses)
	}
	if c.Birthday != "" {
		f = append(f, fBirthday)
	}
	if c.Photo != "" {
		f = append(f, fPhoto)
	}
	if c.Note != "" {
		f = append(f, fNote)
	}
	return f
}
