// Package remotehttp 是核心向「远程 Provider」发起出站 HTTPS 调用的 SSRF 加固客户端（M3，EX-06 / EX-07）。
//
// 它在 internal/platform/ssrf 之上补齐了远程调用需要的几条硬性约束：
//   - 仅 HTTPS；端点必须是规范形式（拒绝十进制 / 八进制 / 十六进制 / 缩写 IP、userinfo、非 ASCII 主机、尾点）；
//   - 解析后的每个 IP 按四类分级（public / private / special / never）：
//     never（元数据地址、链路本地、未指定、组播、广播）任何白名单都不能放行；
//     private（RFC 1918 / ULA / CGNAT）只有管理员白名单的主机名或 CIDR 才能放行；
//     special（回环、保留、文档、NAT64、6to4、Teredo …，含 IPv4 映射绕过）只有显式 CIDR 才能放行；
//   - 「解析 → 校验 → 连接」在同一次拨号内完成，并在 socket connect 之前再校验一次最终地址（DNS 重绑定防护）；
//   - 禁止重定向与代理，限制响应体大小、超时、并发，并按服务熔断。
package remotehttp

import (
	"net"
	"net/netip"
)

// Class 是目标 IP 的风险分级。
type Class int

// IP 分级。
const (
	// ClassPublic 是可路由的公网地址，默认允许（仅限默认端口）。
	ClassPublic Class = iota
	// ClassPrivate 是 RFC 1918 / ULA / CGNAT：仅当管理员白名单覆盖该主机名或网段时才允许。
	ClassPrivate
	// ClassSpecial 是回环、保留、文档、转换前缀等：仅当管理员以显式 CIDR 放行时才允许。
	ClassSpecial
	// ClassNever 是任何白名单都不能放行的地址（云元数据、链路本地、未指定、组播、广播）。
	ClassNever
)

// String 返回分级名称（用于诊断与审计，不含地址本身）。
func (c Class) String() string {
	switch c {
	case ClassPublic:
		return "public"
	case ClassPrivate:
		return "private"
	case ClassSpecial:
		return "special"
	default:
		return "never"
	}
}

func prefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(list))
	for _, s := range list {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

var (
	neverV4 = prefixes(
		"0.0.0.0/8",      // 本网络 / 未指定
		"169.254.0.0/16", // 链路本地，含 169.254.169.254 等云元数据
		"224.0.0.0/4",    // 组播
		"255.255.255.255/32",
		"100.100.100.200/32", // 阿里云元数据
		"168.63.129.16/32",   // Azure WireServer
		"192.0.0.192/32",     // Oracle 元数据
	)
	privateV4 = prefixes(
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"100.64.0.0/10", // CGNAT
	)
	specialV4 = prefixes(
		"127.0.0.0/8",
		"192.0.0.0/24",
		"192.0.2.0/24",
		"192.88.99.0/24",
		"198.18.0.0/15",
		"198.51.100.0/24",
		"203.0.113.0/24",
		"240.0.0.0/4",
	)
	neverV6 = prefixes(
		"::/128",            // 未指定
		"fe80::/10",         // 链路本地
		"ff00::/8",          // 组播
		"fd00:ec2::254/128", // AWS IPv6 元数据
	)
	privateV6 = prefixes("fc00::/7")
	// 全局单播只有 2000::/3；其余（含 ::/8、100::/64、5f00::/16、fec0::/10 …）一律 special。
	globalV6 = netip.MustParsePrefix("2000::/3")
	// 2000::/3 内必须额外排除的转换 / 文档 / 隧道前缀。
	specialV6InGlobal = prefixes(
		"2001::/32",     // Teredo
		"2001:db8::/32", // 文档
		"2001:10::/28",  // ORCHID
		"2001:20::/28",  // ORCHIDv2
		"2001:2::/48",   // 基准测试
		"2002::/16",     // 6to4
		"3fff::/20",     // 文档
	)
)

func inAny(addr netip.Addr, list []netip.Prefix) bool {
	for _, p := range list {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// ClassifyAddr 对 netip.Addr 分级。IPv4 映射 / IPv4 兼容 / NAT64 等嵌入式形式不会被当作公网绕过：
// 映射地址按其嵌入的 IPv4 分级，其余转换前缀整体归入 special。
func ClassifyAddr(addr netip.Addr) Class {
	if !addr.IsValid() {
		return ClassNever
	}
	// 带 zone 的地址（fe80::1%eth0）一律拒绝。
	if addr.Zone() != "" {
		return ClassNever
	}
	addr = addr.WithZone("")
	if addr.Is4In6() {
		return ClassifyAddr(addr.Unmap())
	}
	if addr.Is4() {
		switch {
		case inAny(addr, neverV4):
			return ClassNever
		case inAny(addr, privateV4):
			return ClassPrivate
		case inAny(addr, specialV4):
			return ClassSpecial
		default:
			return ClassPublic
		}
	}
	// IPv6。
	if inAny(addr, neverV6) {
		return ClassNever
	}
	if inAny(addr, privateV6) {
		return ClassPrivate
	}
	// ::1 与 IPv4 兼容 ::a.b.c.d（::/96）、NAT64（64:ff9b::/96、64:ff9b:1::/48）等不在 2000::/3，
	// 落入 special；即使有人把它们的低 32 位写成公网 IPv4 也不会被放行。
	if !globalV6.Contains(addr) || inAny(addr, specialV6InGlobal) {
		return ClassSpecial
	}
	return ClassPublic
}

// Classify 对 net.IP 分级；nil 或非法地址为 ClassNever。
func Classify(ip net.IP) Class {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return ClassNever
	}
	return ClassifyAddr(addr)
}
