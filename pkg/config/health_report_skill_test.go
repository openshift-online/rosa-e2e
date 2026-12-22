package config

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Structural contract checks for the rosa-ci-health-report skill.
//
// The report is produced by the chai-bot runtime from the skill under
// .agents/skills/rosa-ci-health-report/, not by code in this repository.
// These tests read the skill's written contract (the SKILL.md constraints
// and the channel-response / category-breakdown / pass-rates references)
// and assert its structure, so an omission or a contradiction in the
// contract fails `make unit-test` instead of surfacing as a malformed
// report in #wg-rosa-cicd. They do not execute the report run.
//
// They replace the former doc-test suite that guarded the deleted
// .chai-bot/rosa_ci_daily_health_report.md prompt, repointed at the
// skill's live contract (the old file's 1200-character budget and
// line-trimming overflow were superseded by #474's 2900-character budget
// and link-shedding; #478 moved informing-only categories to the thread;
// #495 ordered the breakdown reply by health band).

const (
	skillDir              = "../../.agents/skills/rosa-ci-health-report"
	skillMainPath         = skillDir + "/SKILL.md"
	channelResponsePath   = skillDir + "/references/channel-response.md"
	categoryBreakdownPath = skillDir + "/references/category-breakdown.md"
	passRatesPath         = skillDir + "/references/pass-rates.md"
)

// bandRank is the health-band ordering the summary's mandatory
// pre-composition sort defines: green first, then yellow, red, white.
var bandRank = map[string]int{
	":large_green_circle:":  0,
	":large_yellow_circle:": 1,
	":red_circle:":          2,
	":white_circle:":        3,
}

var (
	// headlineRegex matches the mandatory header line.
	headlineRegex = regexp.MustCompile(`^\*ROSA CI Daily Health -- .*\*$`)
	// categoryLineRegex matches a category line in an example block.
	categoryLineRegex = regexp.MustCompile(`^(:large_green_circle:|:large_yellow_circle:|:red_circle:|:white_circle:) \*`)
)

func loadSkillFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// norm collapses all whitespace runs to single spaces, so assertions do not
// depend on where the prose happens to wrap.
func norm(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// exampleBlocks returns the fenced ``` blocks of a document.
func exampleBlocks(t *testing.T, doc string) [][]string {
	t.Helper()
	var blocks [][]string
	lines := strings.Split(doc, "\n")
	var current []string
	inBlock := false
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "```"):
			if inBlock {
				blocks = append(blocks, current)
				current = nil
			}
			inBlock = !inBlock
		case inBlock:
			current = append(current, line)
		}
	}
	return blocks
}

func TestHealthReportSkillFilesLoad(t *testing.T) {
	for _, p := range []string{skillMainPath, channelResponsePath, categoryBreakdownPath, passRatesPath} {
		loadSkillFile(t, p)
	}
}

func TestHeadlineBlockContract(t *testing.T) {
	doc := loadSkillFile(t, channelResponsePath)
	if !strings.Contains(norm(doc), "Mandatory headline block — never omit") {
		t.Error("the mandatory-headline-block rule is not stated")
	}
	// Every example block that shows a Gating line must show the header
	// directly above it and Non-gating directly below, with nothing between.
	for _, block := range exampleBlocks(t, doc) {
		gating := -1
		for i, line := range block {
			if strings.HasPrefix(line, "*Gating:*") {
				gating = i
				break
			}
		}
		if gating == -1 {
			continue
		}
		if gating == 0 || !headlineRegex.MatchString(block[gating-1]) {
			t.Errorf("example block shows *Gating:* without the header line directly above it: %q", block)
		}
		if gating+1 >= len(block) || !strings.HasPrefix(block[gating+1], "*Non-gating:*") {
			t.Errorf("example block shows *Gating:* without *Non-gating:* directly below it: %q", block)
		}
		// The Informing line, when the example shows one, sits directly
		// after Non-gating.
		for i, line := range block {
			if strings.HasPrefix(line, "*Informing:*") && i > 0 && !strings.HasPrefix(block[i-1], "*Non-gating:*") {
				t.Errorf("example block shows *Informing:* not directly after *Non-gating:*: %q", block)
			}
		}
	}
}

func TestBandOrderRuleStated(t *testing.T) {
	doc := norm(loadSkillFile(t, channelResponsePath))
	for _, phrase := range []string{
		"green (:large_green_circle:) first, then yellow (:large_yellow_circle:), then red (:red_circle:), then white",
		"never emit them in registry order",
	} {
		if !strings.Contains(doc, phrase) {
			t.Errorf("the band-order rule is missing its %q clause", phrase)
		}
	}
	// The breakdown reply uses the same order (rosa-e2e #495).
	breakdown := norm(loadSkillFile(t, categoryBreakdownPath))
	if !strings.Contains(breakdown, "same health-band order the summary's mandatory pre-composition sort produced") {
		t.Error("category-breakdown.md no longer orders rows by health band")
	}
}

func TestExampleCategoryBandOrder(t *testing.T) {
	doc := loadSkillFile(t, channelResponsePath)
	for _, block := range exampleBlocks(t, doc) {
		var ranks []int
		for _, line := range block {
			m := categoryLineRegex.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			ranks = append(ranks, bandRank[m[1]])
		}
		for i := 1; i < len(ranks); i++ {
			if ranks[i] < ranks[i-1] {
				t.Errorf("example category lines are not in band order (bands %v): %q", ranks, block)
			}
		}
	}
}

func TestCharacterBudget(t *testing.T) {
	main := norm(loadSkillFile(t, skillMainPath))
	resp := norm(loadSkillFile(t, channelResponsePath))
	if !strings.Contains(main, "within 2900 characters") {
		t.Error("SKILL.md no longer states the 2900-character budget")
	}
	if !strings.Contains(resp, "targets **2900 characters**") {
		t.Error("channel-response.md no longer states the 2900-character target")
	}
	if !strings.Contains(resp, "~3000-character hard ceiling") {
		t.Error("channel-response.md no longer states the ~3000-character ceiling")
	}
	// The superseded budget must not be reintroduced anywhere in the skill.
	for _, p := range []string{skillMainPath, channelResponsePath, categoryBreakdownPath, passRatesPath} {
		if strings.Contains(loadSkillFile(t, p), "1200") {
			t.Errorf("%s still references the superseded 1200-character budget", p)
		}
	}
}

func TestLinkSheddingOverflowRule(t *testing.T) {
	raw := loadSkillFile(t, channelResponsePath)
	doc := norm(raw)
	for _, phrase := range []string{
		"drop the links from **green, yellow and white** lines together, keeping the links on **red** lines",
		"never a yellow or red line while a healthier one remains",
		"full breakdown in thread",
	} {
		if !strings.Contains(doc, phrase) {
			t.Errorf("the overflow rule is missing its %q clause", phrase)
		}
	}
	// The overflow example demonstrates the rule: red keeps its link while
	// the green/yellow/white lines in the same block carry none.
	for _, block := range exampleBlocks(t, raw) {
		if !containsLine(block, "KMS + Shared VPC down") {
			continue
		}
		for _, line := range block {
			m := categoryLineRegex.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			hasLink := strings.Contains(line, "(<")
			switch m[1] {
			case ":red_circle:":
				if !hasLink {
					t.Errorf("overflow example red line lost its link: %q", line)
				}
			default:
				if hasLink {
					t.Errorf("overflow example non-red line kept its link (should demonstrate shedding): %q", line)
				}
			}
		}
		return
	}
	t.Error("the overflow example block is missing")
}

func TestDegradedValueForms(t *testing.T) {
	raw := loadSkillFile(t, channelResponsePath)
	doc := norm(raw)
	for _, form := range []string{
		"N/A (0/0)",
		"N/A (data unavailable)",
		"trend unavailable",
	} {
		if !strings.Contains(doc, form) {
			t.Errorf("channel-response.md no longer defines the %q form", form)
		}
	}
	// No example block may render a percentage on an N/A form. (The prose
	// legitimately contains the string as the prohibition itself.)
	for _, block := range exampleBlocks(t, raw) {
		for _, line := range block {
			if strings.Contains(line, "N/A (0/0)%") || strings.Contains(line, "N/A (data unavailable)%") {
				t.Errorf("an example renders a percent sign on an N/A form: %q", line)
			}
		}
	}
}

func TestInformingOnlyToThread(t *testing.T) {
	resp := norm(loadSkillFile(t, channelResponsePath))
	if !strings.Contains(resp, "Informing-only categories are not listed inline") {
		t.Error("channel-response.md no longer holds informing-only categories out of the summary")
	}
	if !strings.Contains(resp, "is a count-only rollup") {
		t.Error("the *Informing:* headline rollup rule is missing")
	}
	breakdown := norm(loadSkillFile(t, categoryBreakdownPath))
	if !strings.Contains(breakdown, "including the informing-only categories the summary holds out") {
		t.Error("category-breakdown.md no longer carries the informing-only categories")
	}
}

func TestFooterClauseOrder(t *testing.T) {
	doc := norm(loadSkillFile(t, channelResponsePath))
	want := "clause order: skipped-category count · partial data · complete-breakdown pointer · Sippy · Prow · Dashboard · `Registry drift:`"
	if !strings.Contains(doc, want) {
		t.Error("the canonical footer clause order is missing or changed")
	}
}

func TestThreadingGate(t *testing.T) {
	resp := loadSkillFile(t, channelResponsePath)
	if !strings.Contains(resp, "---THREAD_DETAILS---") {
		t.Error("the first-reply delimiter rule is missing from channel-response.md")
	}
	if !strings.Contains(norm(resp), "Never emit a second `---THREAD_DETAILS---`") {
		t.Error("the single-threading rule is missing from channel-response.md")
	}
	main := loadSkillFile(t, skillMainPath)
	if !strings.Contains(main, "---THREAD_DETAILS---") {
		t.Error("the threading-gate constraint is missing from SKILL.md")
	}
}

func TestHealthBandThresholds(t *testing.T) {
	doc := norm(loadSkillFile(t, passRatesPath))
	for _, phrase := range []string{
		"pass rate >= 80%",
		"pass rate >= 40% and < 80%",
		"pass rate < 40%",
	} {
		if !strings.Contains(doc, phrase) {
			t.Errorf("pass-rates.md no longer states the %q threshold", phrase)
		}
	}
}

func TestArtifactBeforeResponse(t *testing.T) {
	doc := norm(loadSkillFile(t, skillMainPath))
	if !strings.Contains(doc, "Always write the handoff artifact (step 6) before calling `send_response()`") {
		t.Error("SKILL.md no longer requires the handoff artifact before send_response()")
	}
	if strings.Contains(doc, "priv_scm_ensure_fork") {
		t.Error("SKILL.md still references the pre-#474 fork-push artifact flow")
	}
}

func containsLine(block []string, substr string) bool {
	for _, line := range block {
		if strings.Contains(line, substr) {
			return true
		}
	}
	return false
}
