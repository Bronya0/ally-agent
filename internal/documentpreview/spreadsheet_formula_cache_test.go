// SPDX-License-Identifier: GPL-3.0-only
package documentpreview

import (
	"strings"
	"testing"
)

func TestSpreadsheetPreviewKeepsCachedEmptyFormulaString(t *testing.T) {
	parts := sheetFixture(`<worksheet><sheetData><row>
      <c r="A1" t="str"><f>IF(B1="","",B1)</f><v></v></c>
      <c r="B1" t="str"><f>IF(C1="","",C1)</f></c>
      <c r="C1" t="str"><f>UPPER("ok")</f><v>OK</v></c>
      <c r="D1" t="n"><f>1+2</f><v/></c>
    </row></sheetData></worksheet>`)
	page, err := LoadSpreadsheetHTML(t.Context(), archiveFixture(t, ".xlsx", parts))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(page, "=IF(B1") || !strings.Contains(page, `class="s0"></td>`) {
		t.Fatal("preview should display explicit cached empty formula result as a blank cell")
	}
	if !strings.Contains(page, "=IF(C1") || !strings.Contains(page, ">OK</td>") || !strings.Contains(page, ">=1+2</td>") {
		t.Fatal("preview should keep formula fallback with no cached result and display other cached strings")
	}
}
