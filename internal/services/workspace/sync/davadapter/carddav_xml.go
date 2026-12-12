package davadapter

import "strings"

// CardDAV（RFC 6352）的命名空间与请求体。与 CalDAV 共用 xml.go 的有界 DOM / multistatus 解析与 syncCollectionBody。
const nsCardDAV = "urn:ietf:params:xml:ns:carddav"

const (
	propfindAddressbook = hdrXML + `<d:propfind xmlns:d="DAV:" xmlns:card="urn:ietf:params:xml:ns:carddav" xmlns:cs="http://calendarserver.org/ns/"><d:prop>` +
		`<d:resourcetype/><d:current-user-privilege-set/><d:supported-report-set/><cs:getctag/><d:sync-token/>` +
		`<card:supported-address-data/><card:max-resource-size/>` +
		`</d:prop></d:propfind>`

	// 空 filter ⇒ 集合内全部名片（RFC 6352 §8.6：filter 必须出现，可为空）。
	addressbookQueryETags = hdrXML + `<card:addressbook-query xmlns:d="DAV:" xmlns:card="urn:ietf:params:xml:ns:carddav"><d:prop><d:getetag/></d:prop>` +
		`<card:filter/></card:addressbook-query>`
)

func addressbookMultigetBody(hrefs []string) string {
	var b strings.Builder
	b.WriteString(hdrXML + `<card:addressbook-multiget xmlns:d="DAV:" xmlns:card="urn:ietf:params:xml:ns:carddav"><d:prop><d:getetag/><d:getlastmodified/><card:address-data/></d:prop>`)
	for _, h := range hrefs {
		b.WriteString(`<d:href>` + xmlEscape(h) + `</d:href>`)
	}
	b.WriteString(`</card:addressbook-multiget>`)
	return b.String()
}
