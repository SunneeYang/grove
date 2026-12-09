package diff

import (
	"container/list"
	"hash/crc32"
	"path/filepath"
	"strings"
	"sync"

	"grove/internal/core/highlight"
)

const (
	tableCacheMaxEntries = 8
	tableCacheMaxBytes   = 32 << 20
	docCacheMaxEntries   = 16
	docCacheMaxBytes     = 16 << 20
)

type lruEntry[K comparable, V any] struct {
	key       K
	value     V
	sizeBytes int64
}

type byteLRU[K comparable, V any] struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int64
	usedBytes  int64
	items      map[K]*list.Element
	order      *list.List
}

func newByteLRU[K comparable, V any](maxEntries int, maxBytes int64) *byteLRU[K, V] {
	return &byteLRU[K, V]{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		items:      make(map[K]*list.Element, maxEntries),
		order:      list.New(),
	}
}

func (c *byteLRU[K, V]) get(key K) (V, bool) {
	var zero V
	if c == nil {
		return zero, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.items[key]
	if !ok {
		return zero, false
	}
	c.order.MoveToFront(elem)
	return elem.Value.(*lruEntry[K, V]).value, true
}

func (c *byteLRU[K, V]) put(key K, value V, sizeBytes int64) {
	if c == nil || sizeBytes < 0 || sizeBytes > c.maxBytes {
		return
	}
	if sizeBytes == 0 {
		sizeBytes = 64
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		entry := elem.Value.(*lruEntry[K, V])
		c.usedBytes -= entry.sizeBytes
		entry.value = value
		entry.sizeBytes = sizeBytes
		c.usedBytes += sizeBytes
		c.order.MoveToFront(elem)
	} else {
		elem := c.order.PushFront(&lruEntry[K, V]{key: key, value: value, sizeBytes: sizeBytes})
		c.items[key] = elem
		c.usedBytes += sizeBytes
	}
	for len(c.items) > c.maxEntries || c.usedBytes > c.maxBytes {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		entry := oldest.Value.(*lruEntry[K, V])
		delete(c.items, entry.key)
		c.order.Remove(oldest)
		c.usedBytes -= entry.sizeBytes
	}
}

type tableCacheKey struct {
	repo    string
	oid     string
	path    string
	ext     string
	size    int64
	mtimeNs int64
	crc     uint32
}

type docCacheKey struct {
	repo       string
	oid        string
	path       string
	style      string
	size       int64
	mtimeNs    int64
	crc        uint32
	needHL     bool
	needStruct bool
	needYAML   bool
	needTOML   bool
}

type cachedDoc struct {
	data     []byte // populated only for OID-keyed entries so skipBlobFetch can hydrate without cat-file --batch
	analysis highlight.DocumentAnalysis
}

func makeTableCacheKey(repo, path string, src loadedSource) (tableCacheKey, bool) {
	if path == "" || src.err != nil {
		return tableCacheKey{}, false
	}
	ext := strings.ToLower(filepath.Ext(path))
	if src.oid != "" {
		return tableCacheKey{repo: repo, oid: src.oid, ext: ext}, true
	}
	if src.mtimeNs != 0 {
		return tableCacheKey{
			repo:    repo,
			path:    path,
			ext:     ext,
			size:    src.size,
			mtimeNs: src.mtimeNs,
			crc:     crc32.ChecksumIEEE(src.data),
		}, true
	}
	return tableCacheKey{}, false
}

func makeDocCacheKey(repo, path, style string, src loadedSource, opts highlight.DocumentAnalysisOptions) (docCacheKey, bool) {
	if path == "" || src.err != nil {
		return docCacheKey{}, false
	}
	if src.oid != "" {
		return docCacheKey{
			oid:        src.oid,
			path:       path,
			style:      style,
			needHL:     opts.NeedHighlight,
			needStruct: opts.NeedStructure,
			needYAML:   opts.NeedYAML,
			needTOML:   opts.NeedTOML,
		}, true
	}
	if src.mtimeNs != 0 {
		return docCacheKey{
			repo:       repo,
			path:       path,
			style:      style,
			size:       src.size,
			mtimeNs:    src.mtimeNs,
			crc:        crc32.ChecksumIEEE(src.data),
			needHL:     opts.NeedHighlight,
			needStruct: opts.NeedStructure,
			needYAML:   opts.NeedYAML,
			needTOML:   opts.NeedTOML,
		}, true
	}
	return docCacheKey{}, false
}

func estimateTableBytes(sheets []tableSheet) int64 {
	var total int64 = 128
	for _, s := range sheets {
		total += int64(len(s.name)) + int64(len(s.rows))*32
		for _, r := range s.rows {
			total += int64(len(r.values)) * 24
			for _, v := range r.values {
				total += int64(len(v))
			}
		}
	}
	return total
}

func estimateDocBytes(srcLen int, doc cachedDoc) int64 {
	total := int64(srcLen) + int64(len(doc.analysis.Tokens))*24
	for _, row := range doc.analysis.Tokens {
		total += int64(len(row)) * 48
	}
	total += int64(len(doc.analysis.Structure.Tokens)) * 64
	total += int64(len(doc.analysis.Structure.Scopes)) * 80
	total += int64(len(doc.analysis.TOMLLines)) * 64
	if doc.analysis.YAML != nil {
		total += int64(srcLen) * 2
	}
	return max(total, 128)
}
