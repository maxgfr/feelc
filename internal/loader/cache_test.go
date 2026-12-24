package loader

import (
	"fmt"
	"strings"
	"testing"
)

const cacheSrc = "model \"c\" {}\ninput x : number\ndecision d : number = x\n"

func TestCacheHitsAvoidRecompile(t *testing.T) {
	c := NewCache(8)
	cm1, h1, _, err := c.Compile([]byte(cacheSrc))
	if err != nil {
		t.Fatal(err)
	}
	// Same source again → cache hit, identical (pointer-equal) compiled model.
	cm2, h2, _, err := c.Compile([]byte(cacheSrc))
	if err != nil {
		t.Fatal(err)
	}
	if cm1 != cm2 {
		t.Error("cache hit should return the same compiled model pointer")
	}
	if h1 != h2 {
		t.Error("hashes differ across a cache hit")
	}
	if hits, calls := c.Stats(); hits != 1 || calls != 2 {
		t.Errorf("stats = (%d hits, %d calls), want (1, 2)", hits, calls)
	}
	// Result must match a direct compile (cache is transparent).
	_, h3, _, _ := Compile([]byte(cacheSrc))
	if h3 != h1 {
		t.Errorf("cached hash %s != direct compile hash %s", h1, h3)
	}
}

func TestCacheEvictionBounded(t *testing.T) {
	c := NewCache(2)
	for i, s := range []string{
		"model \"a\" {}\ninput x : number\ndecision d : number = x\n",
		"model \"b\" {}\ninput x : number\ndecision d : number = x + 1\n",
		"model \"c\" {}\ninput x : number\ndecision d : number = x + 2\n",
	} {
		if _, _, _, err := c.Compile([]byte(s)); err != nil {
			t.Fatalf("compile %d: %v", i, err)
		}
	}
	if len(c.items) > 2 {
		t.Errorf("cache exceeded its bound: %d entries", len(c.items))
	}
}

// 256 versions of a large model are gigabytes: the cache is bounded by the text it compiled too. The last
// source stays, however large.
func TestCacheBoundedBySourceSize(t *testing.T) {
	c := NewCache(0)
	pad := strings.Repeat("# "+strings.Repeat("x", 98)+"\n", maxCachedSource/100/3)
	for i := range 5 {
		src := []byte(fmt.Sprintf("model \"m%d\" {}\ndecision d : number = %d\n", i, i) + pad)
		if _, _, _, err := c.Compile(src); err != nil {
			t.Fatal(err)
		}
		if len(c.items) > 3 || len(c.items) != len(c.order) {
			t.Fatalf("%d entries of a third of the bound each", len(c.items))
		}
		c.Compile(src)
	}
	if hits, _ := c.Stats(); hits != 5 {
		t.Errorf("%d hits, want 5", hits)
	}
	large := []byte(cacheSrc + pad + pad + pad + pad)
	c.Compile(large)
	if c.Compile(large); len(c.items) != 1 {
		t.Errorf("%d entries with a source over the bound, want it alone", len(c.items))
	}
	if hits, _ := c.Stats(); hits != 6 {
		t.Errorf("%d hits, want 6", hits)
	}
}
