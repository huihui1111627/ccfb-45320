// Package payload 生成服务响应的确定性载荷：同一服务+同一入参，
// 无论在哪个站、哪个实例上执行，返回内容逐字节相同（FNV-1a 哈希一致）。
// 同时负责跨站传输的 gzip 压缩与解压，自测可逐字节验证压缩可逆。
package payload

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"hash/fnv"
	"io"
	"sort"
)

// CanonicalParams 把入参 map 规范化为稳定字符串，保证 map 迭代顺序不影响哈希。
func CanonicalParams(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b bytes.Buffer
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(params[k])
	}
	return b.String()
}

// Hash 计算 FNV-1a 64 位哈希。
func Hash(data []byte) uint64 {
	h := fnv.New64a()
	h.Write(data)
	return h.Sum64()
}

// Build 构造一次服务调用的响应体。
// service：服务名；stationID：实际执行实例所在站（不参与确定性内容，仅保留入参语义）；
// params：入参；sizeKB：响应目标大小（KB）。
// 响应是完全确定的：同样的 (service, params, sizeKB) 产出同样的字节序列。
func Build(service, stationID string, params map[string]string, sizeKB int) []byte {
	_ = stationID // 执行站不得影响响应内容，保留参数仅为调用语义完整
	if sizeKB < 1 {
		sizeKB = 1
	}
	canonical := CanonicalParams(params)
	// 注意：响应头不得包含执行站等环境信息——同一服务同一入参无论在哪个站、
	// 哪个实例执行，都必须返回逐字节相同的内容（自测跨站/本地一致性的前提）。
	header := fmt.Sprintf("SERVICE=%s\nPARAMS=%s\n---\n", service, canonical)

	// 确定性主体：基于 (service, params) 的 FNV 哈希派生育种，
	// 生成高重复度的“星表行”文本——既贴近大响应场景，也让 gzip 有明显压缩率。
	seed := Hash([]byte(service + "|" + canonical))
	var rngstate = seed
	next := func() uint64 {
		// xorshift64，确定性伪随机，不依赖全局 rand。
		x := rngstate
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		rngstate = x
		return x
	}

	target := sizeKB * 1024
	var body bytes.Buffer
	body.Grow(target)
	row := 0
	for body.Len()+len(header) < target {
		catalogID := next() % 100000
		ra := float64(next()%100000) / 100.0
		dec := float64(next()%100000) / 100.0 - 500.0
		mag := float64(next()%10000) / 100.0
		fmt.Fprintf(&body, "CAT-%05d RA=%07.2f DEC=%+08.2f MAG=%05.2f ROW=%d\n",
			catalogID, ra, dec, mag, row)
		row++
	}

	out := make([]byte, 0, len(header)+body.Len())
	out = append(out, header...)
	out = append(out, body.Bytes()...)
	return out
}

// Gzip 压缩。
func Gzip(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Gunzip 解压。
func Gunzip(data []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}
