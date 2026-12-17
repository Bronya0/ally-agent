// SPDX-License-Identifier: GPL-3.0-only
package documentpreview

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func sheetFixture(sheet string) map[string]string {
	return map[string]string{
		"xl/workbook.xml":            `<workbook xmlns:r="rel"><sheets><sheet name="Data" r:id="a"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships><Relationship Id="a" Type="rel/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="b" Type="rel/worksheet" Target="/xl/worksheets/sheet2.xml"/></Relationships>`,
		"xl/worksheets/sheet1.xml":   sheet,
	}
}

func TestSpreadsheetOfficePreview(t *testing.T) {
	parts := sheetFixture(`<worksheet>
		<cols><col min="1" max="2" width="20"/><col min="4" max="4" hidden="1"/></cols>
		<sheetData>
		<row r="1" ht="26"><c r="A1" s="1" t="s"><v>0</v></c><c r="D1" t="inlineStr"><is><t>hidden-col</t></is></c></row>
		<row r="2"/>
		<row r="3"><c r="A3" s="2"><f>external()</f><v>1234.5</v></c><c r="B3" s="3"><v>0.25</v></c><c r="C3" s="4"><v>1</v></c></row>
		<row r="4" hidden="true"><c r="A4" t="inlineStr"><is><t>hidden-row</t></is></c></row>
		</sheetData><mergeCells><mergeCell ref="A1:B2"/></mergeCells>
	</worksheet>`)
	parts["xl/workbook.xml"] = `<workbook xmlns:r="rel"><workbookPr date1904="1"/><bookViews><workbookView activeTab="2"/></bookViews><sheets><sheet name="First" r:id="a"/><sheet name="Hidden" r:id="a" state="veryHidden"/><sheet name="利润 &amp; 费用" r:id="b"/></sheets></workbook>`
	parts["xl/sharedStrings.xml"] = `<sst><si><r><t>合并</t></r><r><t>标题</t></r><rPh><t>phonetic</t></rPh></si></sst>`
	parts["xl/styles.xml"] = `<styleSheet><numFmts><numFmt numFmtId="164" formatCode="yyyy-mm-dd"/></numFmts>
		<fonts><font/><font><b/><i/><color rgb="FF123456"/><sz val="15"/></font></fonts>
		<fills><fill/><fill><patternFill patternType="solid"><fgColor theme="4"/></patternFill></fill></fills>
		<borders><border/><border><bottom style="double"><color rgb="FF006600"/></bottom></border></borders>
		<cellStyleXfs><xf/></cellStyleXfs>
		<cellXfs><xf/><xf fontId="1" fillId="1" borderId="1"><alignment horizontal="center" vertical="center" wrapText="1"/></xf><xf numFmtId="4"/><xf numFmtId="10"/><xf numFmtId="164"/></cellXfs>
	</styleSheet>`
	parts["xl/theme/theme1.xml"] = `<theme><clrScheme><accent1><srgbClr val="C0FFEE"/></accent1></clrScheme></theme>`
	parts["xl/worksheets/sheet2.xml"] = `<worksheet><sheetData><row><c t="inlineStr"><is><t>另一页 &lt;script&gt;</t></is></c><c t="b"><v>1</v></c><c><f>SUM(A2:A3)</f></c></row></sheetData></worksheet>`
	parts["xl/vbaProject.bin"] = "ignored macro"
	name := archiveFixture(t, ".XLSX", parts)
	page, err := LoadSpreadsheetHTML(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`id="s1" checked`, "利润 &amp; 费用", "合并标题", "另一页 &lt;script&gt;", "TRUE", "=SUM(A2:A3)", "1,234.50", "25.00%", "1904-01-02", `rowspan="2" colspan="2"`, "font-weight:bold", "color:#123456", "background-color:#c0ffee", "border-bottom-color:#006600", "text-align:center", "white-space:pre-wrap", "width:145px", "height:26pt", "default-src 'none'"} {
		if !strings.Contains(page, want) {
			t.Errorf("missing preview feature %q", want)
		}
	}
	for _, bad := range []string{"ignored macro", "external()", "<script", "hidden-row", "hidden-col", "Hidden", "phonetic", `<aside class="clipped"`} {
		if strings.Contains(page, bad) {
			t.Errorf("unexpected preview content: %s", bad)
		}
	}
	if err := os.Rename(name, name+".closed"); err != nil {
		t.Fatal(err)
	}
}

func TestSpreadsheetViewBounds(t *testing.T) {
	parts := sheetFixture(`<worksheet><dimension ref="A1:XFD1048576"/><sheetData><row r="1"><c r="A1" t="s"><v>0</v></c><c r="XFD1"><v>999</v></c></row><row r="1048576"><c r="A1048576"><v>999</v></c></row></sheetData></worksheet>`)
	parts["xl/sharedStrings.xml"] = `<sst><si><t>visible</t></si></sst>`
	name := archiveFixture(t, ".xlsx", parts)
	page, err := LoadSpreadsheetHTML(t.Context(), name)
	if err != nil || !strings.Contains(page, "visible") || !strings.Contains(page, `<aside class="clipped"`) || strings.Count(page, "<td") != 1 {
		t.Fatalf("sparse sheet err=%v size=%d", err, len(page))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = LoadSpreadsheetHTML(ctx, name); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	if _, err = LoadSpreadsheetHTML(t.Context(), archiveFixture(t, ".xls", parts)); err == nil {
		t.Fatal("binary Excel is not OOXML")
	}
}

func TestSpreadsheetRejectsNonLocalOrAmbiguousParts(t *testing.T) {
	for _, extra := range []string{"../outside", "xl/../workbook.xml", "XL/WORKBOOK.XML"} {
		parts := sheetFixture("<worksheet/>")
		parts[extra] = "duplicate"
		if _, err := LoadSpreadsheetHTML(t.Context(), archiveFixture(t, ".xlsx", parts)); !errors.Is(err, zip.ErrFormat) && !errors.Is(err, zip.ErrInsecurePath) {
			t.Errorf("%q: %v", extra, err)
		}
	}
	wrong := sheetFixture("<workbook/>")
	if _, err := LoadSpreadsheetHTML(t.Context(), archiveFixture(t, ".xlsx", wrong)); !errors.Is(err, zip.ErrFormat) {
		t.Errorf("non-worksheet: %v", err)
	}
	parts := sheetFixture("<worksheet/>")
	parts["xl/_rels/workbook.xml.rels"] = `<Relationships><Relationship Id="a" Type="rel/worksheet" TargetMode="External" Target="worksheets/sheet1.xml"/></Relationships>`
	if _, err := LoadSpreadsheetHTML(t.Context(), archiveFixture(t, ".xlsx", parts)); err == nil {
		t.Fatal("external sheet accepted")
	}
}

func TestSpreadsheetNumberFormats(t *testing.T) {
	for _, tc := range []struct{ raw, format, want string }{
		{"-1234.567", "#,##0.00;[Red](#,##0.00)", "(1,234.57)"},
		{"2.5", "0", "3"}, {"-2.5", "0", "-3"}, {"1.005", "0.00", "1.01"},
		{"12.5", `0.0"%"`, "12.5%"}, {"12.5", `0.0\%`, "12.5%"},
		{"12", `0";元";(0)`, "12;元"}, {"-12", `0";元";(0)`, "(12)"},
		{"12", `0\;;(0)`, "12;"}, {"-12", `0\;;(0)`, "(12)"},
		{"7", `"2020-"000`, "2020-007"}, {"7", `000\0`, "0070"},
		{"7", `000" kg/h"`, "007 kg/h"}, {"7", `000"[0%]"`, "007[0%]"},
		{"0", `0";元";[Red](0);[Blue]"余额："0.00;@`, "余额：0.00"},
		{"7", `000\"`, `007"`}, {"7", `000\\`, `007\`},
		{"45351.5520833333", `hh:mm" AM/PM"`, "13:15 AM/PM"},
		{"0.125", "0%", "13%"}, {"1.005E-2", "0.00%", "1.01%"},
		{"45351.5520833333", "hh:mm dd/mm/yyyy", "13:15 29/02/2024"},
		{"0.15", "0.##%", "15%"}, {"1.5", "[h]:mm:ss", "36:00:00"},
		{"1.5", "[h]:mm", "36:00"}, {"1.51", "[H]:mm", "36:14"}, {"1.5", "[m]:ss", "2160:00"},
		{"1.5", "[s].00", "1.5"}, {"1.5", "[hh]:mm:ss.0", "1.5"}, {"1.5", "hh:mm", "12:00"},
		{"123", "00000", "00123"}, {"45351.5520833333", "yyyy-mm-dd hh:mm", "2024-02-29 13:15"},
		{"1234.567", "# ?/?", "1234.567"},
		{"1234.567", "[>100]0;[Blue]0.0", "1234.567"}, {"60", "yyyy-mm-dd", "1900-02-29"},
	} {
		if got := sheetNumber(tc.raw, tc.format, false); got != tc.want {
			t.Errorf("%q %q got %q, want %q", tc.raw, tc.format, got, tc.want)
		}
	}
}

func TestSpreadsheetTypedBlankCellsStayEmpty(t *testing.T) {
	parts := sheetFixture(`<worksheet><sheetData><row><c t="s"/><c t="b"/><c t="b"><v>0</v></c></row></sheetData></worksheet>`)
	page, err := LoadSpreadsheetHTML(t.Context(), archiveFixture(t, ".xlsx", parts))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(page, `<aside class="clipped"`) || strings.Count(page, ">FALSE</td>") != 1 || strings.Count(page, `class="s0"></td>`) != 2 {
		t.Fatal("blank shared-string/boolean cells became missing data or false values")
	}
}

func TestSpreadsheetRespectsExplicitlyHiddenValues(t *testing.T) {
	parts := sheetFixture(`<worksheet><sheetData><row>
		<c s="1"><v>0</v></c><c s="1"><v>-12</v></c><c s="1"><v>34</v></c>
		<c s="2"><v>0</v></c><c s="2"><v>-56</v></c>
		<c s="3"><v>98765</v></c><c s="3" t="inlineStr"><is><t>hidden-cell-text</t></is></c>
	</row></sheetData></worksheet>`)
	parts["xl/styles.xml"] = `<styleSheet><numFmts>
		<numFmt numFmtId="164" formatCode="0;-0;;@"/><numFmt numFmtId="165" formatCode="0;;0"/>
		<numFmt numFmtId="166" formatCode=";;;"/>
	</numFmts><cellXfs><xf/><xf numFmtId="164"/><xf numFmtId="165"/><xf numFmtId="166"/></cellXfs></styleSheet>`
	page, err := LoadSpreadsheetHTML(t.Context(), archiveFixture(t, ".xlsx", parts))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`class="num s1"></td>`, `class="num s1">-12</td>`, `class="num s1">34</td>`, `class="num s2">0</td>`, `class="num s2"></td>`, `class="num s3"></td>`, `class="s3"></td>`} {
		if !strings.Contains(page, want) {
			t.Errorf("missing preview cell %q", want)
		}
	}
	for _, bad := range []string{`class="num s1">0</td>`, "-56</td>", "98765", "hidden-cell-text"} {
		if strings.Contains(page, bad) {
			t.Errorf("unexpected hidden value %q", bad)
		}
	}
}
