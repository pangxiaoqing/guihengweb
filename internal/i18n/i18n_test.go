package i18n

import (
	"strings"
	"testing"
)

func TestResolvePath(t *testing.T) {
	reg, err := New([]string{"zh", "en"}, "zh", false)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		path string
		lang string
		segs []string
	}{
		{"/", "zh", nil},
		{"/article/hello", "zh", []string{"article", "hello"}},
		{"/en/article/hello", "en", []string{"article", "hello"}},
		{"/en/", "en", nil},
		{"/fr/article/x", "zh", []string{"fr", "article", "x"}}, // 未知语言按默认处理
	}
	for _, c := range cases {
		lang, segs := reg.ResolvePath(c.path)
		if lang != c.lang {
			t.Errorf("%s lang = %q, want %q", c.path, lang, c.lang)
		}
		if len(segs) != len(c.segs) {
			t.Errorf("%s segs = %v, want %v", c.path, segs, c.segs)
		}
	}
}

func TestURLPath(t *testing.T) {
	reg, _ := New([]string{"zh", "en"}, "zh", false)
	if got := reg.URLPath("zh", "/article/x"); got != "/article/x" {
		t.Errorf("default no prefix, got %q", got)
	}
	if got := reg.URLPath("en", "/article/x"); got != "/en/article/x" {
		t.Errorf("prefixed, got %q", got)
	}
	// TASK-04：需要前缀时根路径不再补尾斜杠，否则 canonical 指向会被 301 的地址
	if got := reg.URLPath("en", ""); got != "/en" {
		t.Errorf("home prefixed, got %q", got)
	}
	if got := reg.URLPath("en", "/"); got != "/en" {
		t.Errorf("home prefixed (rest=/), got %q", got)
	}
	reg2, _ := New([]string{"zh", "en"}, "zh", true)
	if got := reg2.URLPath("zh", "/article/x"); got != "/zh/article/x" {
		t.Errorf("prefix default on, got %q", got)
	}
}

// TASK-04：URLPath 归一化用例——根路径、空路径、尾斜杠、双斜杠、嵌套路径、默认语言。
func TestURLPathNormalization(t *testing.T) {
	// 默认语言 en 且关闭前缀：/ 是唯一英文入口
	def, _ := New([]string{"en", "zh"}, "en", false)
	cases := []struct{ lang, rest, want string }{
		{"en", "", "/"},
		{"en", "/", "/"},
		{"en", "//", "/"},
		{"en", "/article", "/article"},
		{"en", "/article/", "/article"},
		{"en", "//article//x//", "/article/x"},
		{"en", "article/x", "/article/x"}, // 不以 / 开头也要归一
		{"zh", "", "/zh"},
		{"zh", "/", "/zh"},
		{"zh", "/article", "/zh/article"},
		{"zh", "/article/", "/zh/article"},
		{"zh", "//category//products//chopper/", "/zh/category/products/chopper"},
		{"unknown", "/article", "/article"}, // 非法语言回退默认语言，且默认无前缀
	}
	for _, c := range cases {
		if got := def.URLPath(c.lang, c.rest); got != c.want {
			t.Errorf("URLPath(%q,%q) = %q, want %q", c.lang, c.rest, got, c.want)
		}
	}
	// 前缀开启时所有语言都带前缀，且根路径不带尾斜杠
	pref, _ := New([]string{"en", "zh"}, "en", true)
	if got := pref.URLPath("en", ""); got != "/en" {
		t.Errorf("prefix on home = %q, want /en", got)
	}
	if got := pref.URLPath("zh", "/"); got != "/zh" {
		t.Errorf("prefix on zh home = %q, want /zh", got)
	}
	// 不允许产生双斜杠
	for _, c := range cases {
		got := def.URLPath(c.lang, c.rest)
		if strings.Contains(got, "//") {
			t.Errorf("URLPath(%q,%q) = %q 含双斜杠", c.lang, c.rest, got)
		}
	}
}

func TestInvalidDefault(t *testing.T) {
	if _, err := New([]string{"zh"}, "en", false); err == nil {
		t.Error("默认语言不在语言列表中应报错")
	}
}

func TestResolvePathUnknownLangValue(t *testing.T) {
	reg, _ := New([]string{"zh", "en"}, "zh", false)
	lang, segs := reg.ResolvePath("/fr/article/x")
	if lang != "zh" {
		t.Errorf("未知语言 lang = %q, want zh", lang)
	}
	if len(segs) != 3 || segs[0] != "fr" {
		t.Errorf("未知语言 segs = %v", segs)
	}
}

func TestNewDedupe(t *testing.T) {
	reg, err := New([]string{"zh", "zh", "en"}, "zh", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(reg.All()); got != 2 {
		t.Errorf("去重后语言数 = %d, want 2", got)
	}
}
