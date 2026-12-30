# How we would like reports written

## Layout and length

Under one page, with these sections in this order: Summary, Impact, Affected code, Reproduction,
Suggested fix.

## What every report should state

- The attacker's starting position (anonymous, check target, member with which role, agent) and whether
  the finding applies to SaaS mode, self-hosted, or both.
- The commit, the file and line, and the route or the check type that reaches the faulty code.
- A reproduction that runs offline against a server started as in `threat_model.md`: a Go test, or
  `curl` commands with their output.
- The severity, with the line of `threat_model.md` it follows.

## Style

- One root cause per report. List the other places that share it instead of sending one report each.
- Start the title with the package or the app, for example `egress:` or `dash0:`.
- Say what was run and what was only read in the code.
- Use `acme` and `acme.com` as example names, never a real company.
