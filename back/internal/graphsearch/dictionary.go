package graphsearch

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Name struct {
	Entity string // 当前授权知识库中的活跃实体 UUID。
	Text   string // 实体规范名或别名；停用词不应传入。
}

type Dictionary struct {
	nodes []trieNode       // 当前知识库一个词典代次的不可变自动机。
	names map[int][]string // 终止节点关联的实体；多义词直接跳过。
	sizes map[int]int      // 每个终止节点的规范化词长。
}

type trieNode struct {
	next   map[rune]int // 子状态。
	fail   int          // 失败回退状态。
	suffix int          // 最近的有输出后缀，否则为 0。
}

// NewDictionary 从单库活跃规范名及别名构建有限的 Aho–Corasick 自动机。
// 由调用者按 space/kb/词典代次持有；不会使用全局可变缓存。
func NewDictionary(names []Name) (*Dictionary, error) {
	if len(names) > 16000 {
		return nil, errors.New("知识库实体词典超出预算")
	}
	d := &Dictionary{nodes: []trieNode{{next: make(map[rune]int)}}, names: make(map[int][]string), sizes: make(map[int]int)}
	// 1. 短词不进入自动机，同一词映射到多个实体时标记为歧义。
	for _, name := range names {
		if !canonicalID(name.Entity) || len(name.Text) > 512 || !utf8.ValidString(name.Text) || strings.ContainsRune(name.Text, 0) {
			return nil, errors.New("知识库实体词典项无效")
		}
		word := []rune(normalize(name.Text))
		if len(word) < 2 || len(word) > 64 {
			continue
		}
		state := 0
		for _, r := range word {
			x := d.nodes[state].next[r]
			if x == 0 {
				if len(d.nodes) == 100000 {
					return nil, errors.New("知识库实体词典超出节点预算")
				}
				x = len(d.nodes)
				d.nodes[state].next[r] = x
				d.nodes = append(d.nodes, trieNode{next: make(map[rune]int)})
			}
			state = x
		}
		if ids := d.names[state]; len(ids) < 2 && !slices.Contains(ids, name.Entity) {
			d.names[state] = append(ids, name.Entity)
			d.sizes[state] = len(word)
		}
	}
	// 2. 广度优先构造失败链，保留可以在同一位置命中的短后缀。
	queue := make([]int, 0, len(d.nodes)-1)
	for _, next := range d.nodes[0].next {
		queue = append(queue, next)
	}
	for i := 0; i < len(queue); i++ {
		x := queue[i]
		for ch, next := range d.nodes[x].next {
			f := d.step(d.nodes[x].fail, ch)
			d.nodes[next].fail = f
			d.nodes[next].suffix = d.nodes[f].suffix
			if len(d.names[f]) == 1 {
				d.nodes[next].suffix = f
			}
			queue = append(queue, next)
		}
	}
	return d, nil
}

type nameHit struct {
	id    string // 唯一对应的实体 UUID。
	begin int    // 规范化问句的位置。
	end   int    // 命中词最后一个字符位置。
}

// Match 在自然语言问句中查找唯一对应的实体，长词优先，同名歧义和重叠项不扩展。
func (d *Dictionary) Match(question string, limit int) []string {
	if limit < 1 || len(question) > 4*1000 || !utf8.ValidString(question) {
		return []string{}
	}
	state := 0
	var hits []nameHit
	for i, ch := range []rune(normalize(question)) {
		state = d.step(state, ch)
		for at := state; at > 0; at = d.nodes[at].suffix {
			if ids := d.names[at]; len(ids) == 1 {
				hits = append(hits, nameHit{id: ids[0], begin: i - d.sizes[at] + 1, end: i})
			}
		}
	}
	// 1. 按长度和位置确定排序，避免内部 map 遍历顺序改变召回行为。
	slices.SortFunc(hits, func(a, b nameHit) int {
		if n := cmp.Compare(b.end-b.begin, a.end-a.begin); n != 0 {
			return n
		}
		if n := cmp.Compare(a.begin, b.begin); n != 0 {
			return n
		}
		return cmp.Compare(a.id, b.id)
	})
	out := []string{}
	var accepted []nameHit
	for _, hit := range hits {
		if slices.Contains(out, hit.id) || slices.ContainsFunc(accepted, func(i nameHit) bool { return hit.begin <= i.end && i.begin <= hit.end }) {
			continue
		}
		out = append(out, hit.id)
		accepted = append(accepted, hit)
		if len(out) == min(limit, 8) {
			break
		}
	}
	return out
}

func (d *Dictionary) step(state int, ch rune) int {
	for state != 0 && d.nodes[state].next[ch] == 0 {
		state = d.nodes[state].fail
	}
	return d.nodes[state].next[ch]
}

func normalize(text string) string {
	var b strings.Builder
	blank := false
	for _, r := range text {
		if unicode.IsSpace(r) {
			blank = b.Len() != 0
			continue
		}
		if blank {
			b.WriteByte(' ')
			blank = false
		}
		if r >= '\uff01' && r <= '\uff5e' {
			r -= 0xfee0
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}
