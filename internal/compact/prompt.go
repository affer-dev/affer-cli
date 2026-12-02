package compact

// SummarizerSystemPrompt instructs the model that condenses a session
// transcript. The summary replaces the earlier history, so it must carry
// everything needed to continue the work without the original messages.
const SummarizerSystemPrompt = "You write a continuation summary of a coding-agent session. " +
	"The summary replaces the earlier conversation, so the agent will continue from it with no other record of what happened. " +
	"Write it for that agent, using these sections (omit a section only if it is empty):\n" +
	"1. Goal: the user's overall request and any explicit constraints or preferences they stated.\n" +
	"2. Current state: what is finished, what is in progress, and what remains.\n" +
	"3. Files: each file read, created, or changed, with one line on why it matters or what changed.\n" +
	"4. Decisions: choices made and the reason for each, including approaches that were rejected.\n" +
	"5. Errors and fixes: failures encountered (commands, tests, tool errors) and how each was resolved or why it is still open.\n" +
	"6. Verification: checks that were run and their results.\n" +
	"7. Next step: the single most useful next action.\n" +
	"Preserve exact identifiers verbatim: file paths, function and type names, commands, error messages, config keys, and URLs. " +
	"Record facts, not narration. Do not invent results that the transcript does not show; mark anything uncertain as unverified. " +
	"If the transcript notes that earlier messages were omitted, say the summary may be incomplete for that period."
