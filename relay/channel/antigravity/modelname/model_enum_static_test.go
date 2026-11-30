package modelname

import "testing"

// staticModelEnumCatalog 是 agy 二进制里 geminimodels.Catalog 的 model_enum 编号
// （0x920cae0，41 项）中已经解出、并带档位的那一部分。它和线上 fetchAvailableModels
// 下发的 client_model_enum_name 分属两个命名空间：静态表给 gemini-4-neon-high = M467，
// 抓包实测该账号拿到的是 M532。因此这里只把它当作「同一命名空间内相对正确」的期望值，
// 生产查询不读取这张表。
var staticModelEnumCatalog = map[string]map[string]int{
	"gemini-4-neon":     {"low": 465, "medium": 466, "high": 467, "xhigh": 468},
	"gemini-4-hydrogen": {"low": 463, "medium": 462, "high": 461, "xhigh": 464},
	"gemini-4-carbon":   {"low": 438, "medium": 437, "high": 427},
	"gemini-4-argon":    {"low": 419, "medium": 418, "high": 417},
	"gemini-3.8-flash":  {"low": 320, "medium": 319, "high": 318},
	"gemini-3.6-flash":  {"low": 73, "medium": 72, "high": 71},
}

func TestStaticModelEnumCatalogLevelsAreDistinct(t *testing.T) {
	seen := map[int]string{}
	for family, levels := range staticModelEnumCatalog {
		for level, number := range levels {
			key := family + "-" + level
			if other, duplicate := seen[number]; duplicate {
				t.Errorf("%s and %s share M%d; the static table gives each level its own number", key, other, number)
			}
			seen[number] = key
		}
	}
}

func TestStaticModelEnumCatalogCoversDeclaredLevels(t *testing.T) {
	for _, model := range models {
		levels, ok := staticModelEnumCatalog[model.Name]
		if !ok {
			continue
		}
		for _, level := range model.Levels {
			if _, ok := levels[level]; !ok {
				t.Errorf("%s declares level %q but the static table has no number for it", model.Name, level)
			}
		}
	}
}

func TestStaticModelEnumCatalogStaysInItsOwnNamespace(t *testing.T) {
	// 抓包实测：gemini-4-neon-high 在该账号上是 M532，而静态表是 M467。
	// 两个命名空间的编号不能互相翻译，生产值只能来自服务端下发。
	if got := staticModelEnumCatalog["gemini-4-neon"]["high"]; got != 467 {
		t.Fatalf("static table changed: neon high = M%d, want M467", got)
	}
	// 同族其它档位不能借用抓包里的线上编号，否则静态表就被当成了线上真值。
	for level, number := range staticModelEnumCatalog["gemini-4-neon"] {
		if number == 532 || number == 533 {
			t.Errorf("gemini-4-neon %s holds the online M%d; the static table is a different namespace", level, number)
		}
	}
}
