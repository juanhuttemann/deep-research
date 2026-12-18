# Public evidence fixture

`http-status-codes.csv` is the IANA HTTP Status Code Registry downloaded on
2026-11-14 from:

https://www.iana.org/assignments/http-status-codes/http-status-codes-1.csv

The main regression uses the complete CSV unchanged. A second controlled
layout builds a shorter client-error table from its rows and places it under
the registry heading and classification notes from:

https://www.iana.org/assignments/http-status-codes/http-status-codes.xhtml

This controlled layout tests excerpt budgeting; it is not a claim about how
any scraper formats the live registry. The frozen data keeps the test offline.
The requested row is public protocol data, not a personal research example.

`http-status-codes.md` is a frozen Markdown rendering of the public registry
HTML at https://www.iana.org/assignments/http-status-codes, captured on
2026-11-14 through the configured Firecrawl page extractor. The extractor
service version was not recorded. It preserves the rendering that exposed
the passage-selection defect; tests do not require the live service.

SHA-256:

- CSV: `6098f56a5f25ca050313838886090a5e58a40ca72c2b44eb19d5ac7c9f6b4896`
- Markdown: `52e162d926a6bb6bbdb17feec026a6ce7a4bc3d64b72224a012901551da43812`

`census-vintage-2024-cities.md` is the U.S. Census Bureau press release
"Population Growth Reported Across Cities and Towns in All U.S. Regions"
(May 15, 2025), public U.S. government data, as the configured Firecrawl page
extractor delivered it during a research run on 2026-11-15, from:

https://www.census.gov/newsroom/press-releases/2025/vintage-2024-popest.html

It is stored unchanged. Its Table 3 lists the 15 most populous cities on
July 1, 2024; the run that fetched it was asked for the five most populous
and reported that no retrieved text stated them, because the excerpt left
the tables out.

- Markdown: `78737c3c9ce686cc882f414ead4284dcd97a4195d6de11d46c0586d670088d2f`

## `direct-<version>/`

The built-in reader's output at each `DirectReaderVersion`, pinned by
`TestDirectReaderOutputIsPinned`: `page.md` is the extracted text of the
test's HTML page, and `plain.sha256` the digest and length of a plain-text
page cut at the cap. From version 3, `next.md` and `linked.md` are the
readings of two pages with no text in their markup, taken from their
Next.js data and their JSON-LD. A revisit compares two readings only at one version.
When the reader's output rules change on purpose, bump the version and write
the new version's folder (`UPDATE_DIRECT_GOLDEN=1`); never rewrite an
existing version's.
