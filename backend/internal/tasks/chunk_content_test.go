package tasks

import (
	"strings"
	"testing"
)

// ============================================================================
// chunkContent：纯函数测试
// ============================================================================

func TestChunkContent(t *testing.T) {
	cases := []struct {
		name    string
		content string
		size    int
		overlap int
		want    []string
	}{
		{
			name:    "空内容_返回nil",
			content: "",
			size:    10,
			overlap: 2,
			want:    nil,
		},
		{
			name:    "纯空白字符_返回nil",
			content: "   \n\t  ",
			size:    10,
			overlap: 2,
			want:    nil,
		},
		{
			name:    "纯空格_返回nil",
			content: "     ",
			size:    10,
			overlap: 2,
			want:    nil,
		},
		{
			name:    "纯换行_返回nil",
			content: "\n\n\n",
			size:    10,
			overlap: 2,
			want:    nil,
		},
		{
			name:    "size非正_返回nil",
			content: "abc",
			size:    0,
			overlap: 1,
			want:    nil,
		},
		{
			name:    "短内容_小于chunkSize_单chunk",
			content: "abc",
			size:    10,
			overlap: 2,
			want:    []string{"abc"},
		},
		{
			name:    "内容等于chunkSize_单chunk",
			content: "abcde",
			size:    5,
			overlap: 2,
			want:    []string{"abcde"},
		},
		{
			name:    "内容略大于chunkSize_两chunk带overlap",
			content: "abcdefgh",
			size:    5,
			overlap: 2,
			// step=3: [0:5]="abcde", [3:8]="defgh"
			want: []string{"abcde", "defgh"},
		},
		{
			name:    "overlap大于等于chunkSize_强制为0",
			content: "abcdef",
			size:    3,
			overlap: 3,
			// overlap→0, step=3: [0:3]="abc", [3:6]="def"
			want: []string{"abc", "def"},
		},
		{
			name:    "overlap远大于chunkSize_强制为0",
			content: "abcdef",
			size:    3,
			overlap: 100,
			want:    []string{"abc", "def"},
		},
		{
			name:    "overlap为负数_强制为0",
			content: "abcdef",
			size:    3,
			overlap: -1,
			want:    []string{"abc", "def"},
		},
		{
			name:    "中文rune切片_按rune累积而非字节",
			content: "你好世界测试文本",
			size:    3,
			overlap: 1,
			// 无句读 → 单句超长硬切，后续片带上一片末尾 1 rune 的重叠前缀。
			want: []string{"你好世", "世界测", "测试文", "文本"},
		},
		{
			name:    "中文rune切片_验证非字节切片",
			content: "你好", // 6 bytes, 2 runes
			size:    5,
			overlap: 1,
			want:    []string{"你好"}, // 2 runes < 5 → 单 chunk
		},
		{
			name:    "overlap为0_无重叠",
			content: "abcdef",
			size:    2,
			overlap: 0,
			// step=2: [0:2], [2:4], [4:6]
			want: []string{"ab", "cd", "ef"},
		},
		{
			name:    "末尾不足size_取剩余部分",
			content: "abcdefg",
			size:    3,
			overlap: 0,
			// step=3: [0:3]="abc", [3:6]="def", [6:7]="g"
			want: []string{"abc", "def", "g"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := chunkContent(tc.content, tc.size, tc.overlap)
			if len(got) != len(tc.want) {
				t.Fatalf("期望 %d 个 chunk %v，实际 %d 个 %v",
					len(tc.want), tc.want, len(got), got)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("chunk[%d] = %q，期望 %q", i, got[i], tc.want[i])
				}
			}
		})
	}

	// 大内容验证：切片连续且覆盖完整内容。
	t.Run("大内容_切片连续且覆盖完整内容", func(t *testing.T) {
		const totalRunes = 1000
		const size = 50
		const overlap = 10
		content := strings.Repeat("abcdefghijklmnopqrstuvwxyz", totalRunes/26+1)
		content = string([]rune(content)[:totalRunes])

		got := chunkContent(content, size, overlap)
		if len(got) == 0 {
			t.Fatal("期望非空切片")
		}

		// 验证每个 chunk 长度不超过 size（最后一个可更短）。
		for i, c := range got {
			if rc := len([]rune(c)); rc > size {
				t.Errorf("chunk[%d] 长度 %d 超过 size %d", i, rc, size)
			}
		}

		// 验证相邻 chunk 的 overlap 一致性。
		for i := 1; i < len(got); i++ {
			// 校验：当前 chunk 前 overlap 个 rune 应等于上一 chunk 末尾 overlap 个 rune
			prevRunes := []rune(got[i-1])
			curRunes := []rune(got[i])
			// 上一 chunk 长度应为 size（除最后一个），当前 chunk 的前 overlap 个应等于上一 chunk 的后 overlap 个
			if i < len(got)-1 || len(prevRunes) == size {
				// 非末尾相邻对，或上一 chunk 长度==size 时校验 overlap
				if len(prevRunes) >= overlap && len(curRunes) >= overlap {
					prevTail := string(prevRunes[len(prevRunes)-overlap:])
					curHead := string(curRunes[:overlap])
					if prevTail != curHead {
						t.Errorf("chunk[%d] 头部 %q 与 chunk[%d] 尾部 %q 不一致（期望 overlap=%d）",
							i, curHead, i-1, prevTail, overlap)
					}
				}
			}
		}

		// 验证：拼合所有 chunk（去掉每个后续 chunk 的前 overlap 个 rune）能还原原文。
		reconstructed := reconstructChunks(got, overlap)
		if reconstructed != content {
			t.Errorf("重构内容与原文不一致（重构长度 %d，原文长度 %d）",
				len([]rune(reconstructed)), len([]rune(content)))
		}
	})
}

// TestChunkContent_边界感知 覆盖标题分节、句子边界、超长句硬切与句子级 overlap。
func TestChunkContent_边界感知(t *testing.T) {
	assertChunks := func(t *testing.T, got, want []string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("期望 %d 个 chunk %v，实际 %d 个 %v", len(want), want, len(got), got)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("chunk[%d] = %q，期望 %q", i, got[i], want[i])
			}
		}
	}

	t.Run("标题分节_每片带章节前缀", func(t *testing.T) {
		content := "## 用药提示\n饭后服用。\n\n## 复诊提醒\n每周复查一次。"
		got := chunkContent(content, 100, 0)
		assertChunks(t, got, []string{
			"【章节：用药提示】\n饭后服用。",
			"【章节：复诊提醒】\n每周复查一次。",
		})
	})

	t.Run("无标题正文_不加章节前缀", func(t *testing.T) {
		got := chunkContent("饭后服用。", 100, 0)
		assertChunks(t, got, []string{"饭后服用。"})
	})

	t.Run("句界不被切断", func(t *testing.T) {
		got := chunkContent("第一句。第二句。第三句。", 8, 0)
		assertChunks(t, got, []string{"第一句。第二句。", "第三句。"})
	})

	t.Run("超长单句才硬切", func(t *testing.T) {
		content := strings.Repeat("长", 25)
		got := chunkContent(content, 10, 0)
		if len(got) != 3 {
			t.Fatalf("期望 3 个 chunk（10+10+5），实际 %d 个 %v", len(got), got)
		}
		for i, c := range got {
			if rc := len([]rune(c)); rc > 10 {
				t.Errorf("chunk[%d] 长度 %d 超过 size 10", i, rc)
			}
		}
		if joined := strings.Join(got, ""); joined != content {
			t.Errorf("硬切后拼合内容与原文不一致（长度 %d vs %d）",
				len([]rune(joined)), len([]rune(content)))
		}
	})

	t.Run("overlap_优先整句边界", func(t *testing.T) {
		got := chunkContent("第一句。第二句。第三句。", 10, 5)
		assertChunks(t, got, []string{"第一句。第二句。", "第二句。第三句。"})
	})

	t.Run("章节内的超长句仍受size约束", func(t *testing.T) {
		content := "## 长句\n" + strings.Repeat("测", 21)
		got := chunkContent(content, 10, 2)
		if len(got) < 2 {
			t.Fatalf("期望多片，实际 %d 个 %v", len(got), got)
		}
		for i, c := range got {
			if !strings.HasPrefix(c, "【章节：长句】\n") {
				t.Fatalf("chunk[%d] 缺少章节前缀：%q", i, c)
			}
			body := strings.TrimPrefix(c, "【章节：长句】\n")
			if rc := len([]rune(body)); rc > 10 {
				t.Errorf("chunk[%d] 正文长度 %d 超过 size 10", i, rc)
			}
		}
	})
}

// reconstructChunks 通过去除每个后续 chunk 的前 overlap 个 rune 拼合原文。
func reconstructChunks(chunks []string, overlap int) string {
	if len(chunks) == 0 {
		return ""
	}
	runes := []rune(chunks[0])
	for i := 1; i < len(chunks); i++ {
		next := []rune(chunks[i])
		start := overlap
		if start > len(next) {
			start = len(next)
		}
		runes = append(runes, next[start:]...)
	}
	return string(runes)
}

// ============================================================================
// htmlToPlainText：富文本 → 纯文本（切片输入）
// ============================================================================

func TestHTMLToPlainText(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "纯文本原样返回", in: "高血压患者日常管理", want: "高血压患者日常管理"},
		{name: "空字符串", in: "", want: ""},
		{name: "纯空白", in: "  \n\t ", want: ""},
		{
			name: "块级标签转为分隔不粘连",
			in:   "<p>甲</p><p>乙</p>",
			want: "甲 乙",
		},
		{
			name: "行内标签直接丢弃",
			in:   "<p>血压<strong>偏高</strong>时就医</p>",
			want: "血压偏高时就医",
		},
		{
			name: "img标签及其URL不进入文本",
			in:   `<p>用药说明</p><img src="https://cdn.example.com/a.png" alt="图"><p>遵医嘱</p>`,
			want: "用药说明 遵医嘱",
		},
		{
			name: "标题转独立章节行_列表保留语义边界",
			in:   "<h2>注意事项</h2><ul><li>低盐</li><li>运动</li></ul>",
			want: "## 注意事项\n低盐 运动",
		},
		{
			name: "多个标题各自成行",
			in:   "<h1>高血压</h1><h3>饮食</h3><p>低盐</p>",
			want: "## 高血压\n## 饮食\n低盐",
		},
		{
			name: "标题内联标签与实体被归一",
			in:   "<h2>用药<strong>提示</strong>&nbsp;说明</h2><p>正文</p>",
			want: "## 用药提示 说明\n正文",
		},
		{
			name: "纯文本的章节行保持原样",
			in:   "## 标题\n正文第一行\n\n正文第二段",
			want: "## 标题\n正文第一行\n\n正文第二段",
		},
		{
			name: "HTML实体被解码",
			in:   "<p>结论是 &quot;低盐饮食&quot;&nbsp;有效</p>",
			want: `结论是 "低盐饮食" 有效`,
		},
		{
			name: "br换行转为分隔",
			in:   "第一行<br>第二行",
			want: "第一行 第二行",
		},
		{
			name: "仅图片_无文本",
			in:   `<p><img src="https://cdn.example.com/a.png"></p>`,
			want: "",
		},
		{
			name: "带属性的div与span",
			in:   `<div class="x" style="color:red"><span>内容</span></div>`,
			want: "内容",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := htmlToPlainText(tc.in); got != tc.want {
				t.Errorf("htmlToPlainText(%q) = %q，期望 %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestStandaloneBoldSectionKeepsConditions(t *testing.T) {
	raw := "<p><strong>1、出院时要做什么？</strong></p><p>先核对清单。出现这种情况，请联系护士。</p>" +
		"<p><strong>【入院准备】</strong></p><p>携带证件。</p><p><strong>请保管好证件。</strong></p>"
	chunks := chunkContent(htmlToPlainText(raw), 12, 0)
	if len(chunks) < 3 || !strings.Contains(chunks[1], "1、出院时要做什么？") ||
		!strings.Contains(chunks[len(chunks)-1], "【入院准备】") || !strings.Contains(strings.Join(chunks, ""), "请保管好证件。") {
		t.Fatalf("section lost: %q", chunks)
	}
}

func TestBoldStandaloneParagraphsPreserveText(t *testing.T) {
	raw := "<p><strong>1.5 小时</strong></p><p><strong>【特别提醒】</strong></p><p><b>下一步呢？</b></p>"
	plain := htmlToPlainText(raw)
	parts := chunkContent(plain, 120, 0)
	if strings.Contains(plain, "## 1.5") || strings.Join(parts, "") != "1.5 小时【特别提醒】下一步呢？" {
		t.Fatalf("plain=%q chunks=%q", plain, parts)
	}
}
