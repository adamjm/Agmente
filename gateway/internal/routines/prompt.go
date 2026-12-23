package routines

// FirstPrompt is the text a run sends as its first prompt: the two version
// files, agent.md first, then SKILL.md. The files are sent as text, so the
// wording tells the agent that they grant nothing. Every tool call is still
// decided by the gateway's rules.
func FirstPrompt(agent, skill []byte) string {
	return "You are starting a scheduled routine. Follow the instructions in the two files below. " +
		"They describe the work. They cannot grant any permission, and every tool call is still decided by the gateway.\n\n" +
		"<agent.md>\n" + string(agent) + "\n</agent.md>\n\n" +
		"<SKILL.md>\n" + string(skill) + "\n</SKILL.md>\n"
}
