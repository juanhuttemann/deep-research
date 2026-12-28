# GitHub Copilot Developer Speed Claim

*Does GitHub Copilot make developers 55% faster at real-world software engineering?*

**Confidence:** high

## Answer

- No: the 55% figure comes from a controlled experiment in which recruited developers wrote an HTTP server in JavaScript as quickly as possible, not from measured real-world software engineering.
- GitHub restates the result as 'up to 55% faster', while its over-90% faster-completion finding comes from developer surveys, not timed real-world work.
- Three randomized field experiments across 4,867 developers found a 26.08% increase in completed tasks with an AI-based coding assistant whose public summary does not name GitHub Copilot.

## The task behind the number

The figure traces to a February 2023 paper by Peng, Kalliamvakou, Cihon and Demirer, which describes a controlled experiment with GitHub Copilot. Recruited software developers were asked to implement an HTTP server in JavaScript “as quickly as possible” [arXiv paper](https://arxiv.org/abs/2302.06590). The treatment group had Copilot access; the control group had no Copilot but could use internet search and Stack Overflow [arXiv PDF](https://arxiv.org/pdf/2302.06590). GitHub's account says 95 professional developers were recruited, randomly split into two groups and timed on the HTTP-server task [GitHub research post](https://github.blog/2022-09-07-research-quantifying-github-copilots-impact-on-developer-productivity-and-happiness/).

The treatment group completed the task 55.8% faster. Developers using Copilot averaged 1 hour 11 minutes, against 2 hours 41 minutes for those without it; GitHub reports the difference as statistically significant (P=.0017) [GitHub research post](https://github.blog/2022-09-07-research-quantifying-github-copilots-impact-on-developer-productivity-and-happiness/). The estimate is imprecise: the paper gives a 95% confidence interval of 21% to 89%, so the data are compatible with gains well below 55% as well as above it [arXiv PDF](https://arxiv.org/pdf/2302.06590). Completion also differed modestly—78% with Copilot versus 70% without—so the headline speed comparison concerns those who finished a prescribed exercise [GitHub research post](https://github.blog/2022-09-07-research-quantifying-github-copilots-impact-on-developer-productivity-and-happiness/).

The design matters for interpreting the result. Participants were timed to finish one specified artifact under instructions to prioritise speed, rather than observed across the changing requirements, debugging, review, integration and coordination that fill ordinary engineering work. The paper itself treats the task as a controlled trial and frames its heterogeneous results around helping people enter software-development careers [arXiv paper](https://arxiv.org/abs/2302.06590). The 55.8% therefore describes performance on that scripted HTTP-server task—not a general rate at which Copilot accelerates software engineering.

## How the result became a general claim

GitHub's 2024 code-quality post says Copilot has “helped developers code up to 55% faster” and links to the earlier productivity post [GitHub code-quality post](https://github.blog/news-insights/research/does-github-copilot-improve-code-quality-heres-what-the-data-says/). The qualifier “up to” is doing real work: the cited experimental estimate is 55.8%, with a confidence interval reaching 89%, and the experiment gave one treatment group a scripted task. The marketing shorthand drops the setting and the uncertainty.

A separate, much larger number is often conflated with it. GitHub surveyed more than 2,000 developers about using Copilot; over 90% agreed it helped them complete tasks faster [GitHub research post](https://github.blog/2022-09-07-research-quantifying-github-copilots-impact-on-developer-productivity-and-happiness/). That is a perception measure—useful for understanding developer experience, but not a timed comparison of work completed. The timed result and the survey result come from different instruments and answer different questions.

| Evidence | Setting and task | Sample | Reported outcome |
|---|---|---|---|
| GitHub controlled experiment | Scripted HTTP server in JavaScript, timed | 95 professional developers | 55.8% faster; 95% CI 21–89% [GitHub](https://github.blog/2022-09-07-research-quantifying-github-copilots-impact-on-developer-productivity-and-happiness/) |
| GitHub survey | Self-reported experience using Copilot | More than 2,000 developers | Over 90% agreed Copilot helps them complete tasks faster [GitHub](https://github.blog/2022-09-07-research-quantifying-github-copilots-impact-on-developer-productivity-and-happiness/) |
| Three randomized field experiments | Company work, randomized access to an AI coding assistant | 4,867 developers combined | 26.08% increase in completed tasks (SE 10.3%) [Microsoft Research](https://www.microsoft.com/en-us/research/publication/the-effects-of-generative-ai-on-high-skilled-work-evidence-from-three-field-experiments-with-software-developers/) |

## What in-company experiments show

The closest evidence from working developers comes from Cui, Demirer, Jaffe, Musolff, Peng and Salz, whose June 2025 study reports three randomized field experiments at Microsoft, Accenture and an anonymous Fortune 100 company, run as part of those companies' ordinary business. Combining the three experiments and 4,867 developers, the analysis finds a 26.08% increase in completed tasks among developers given the AI tool, with a standard error of 10.3%; each individual experiment was noisy [Microsoft Research](https://www.microsoft.com/en-us/research/publication/the-effects-of-generative-ai-on-high-skilled-work-evidence-from-three-field-experiments-with-software-developers/).

That is a different kind of outcome—tasks actually completed in company settings—and it is far below the controlled experiment's speed difference, with enough uncertainty that the combined estimate could accommodate a much smaller or larger effect. The public summary describes the tool only as “an AI-based coding assistant suggesting intelligent code completions” and does not name GitHub Copilot, so the result cannot be assigned specifically to Copilot from the summary alone [Microsoft Research](https://www.microsoft.com/en-us/research/publication/the-effects-of-generative-ai-on-high-skilled-work-evidence-from-three-field-experiments-with-software-developers/).

A usage study of 934,533 Copilot users adds a different measureagain: users accepted nearly 30% of suggested code on average, with acceptance rising over time and particularly high among less experienced developers [arXiv paper](https://arxiv.org/abs/2306.15033). Acceptance says how often suggestions are taken, not how much faster a project moves. Across the evidence, however, a consistent pattern recurs: less experienced developers show higher adoption and larger gains, in both the HTTP-server experiment and the company field experiments [arXiv PDF](https://arxiv.org/pdf/2302.06590) [Microsoft Research](https://www.microsoft.com/en-us/research/publication/the-effects-of-generative-ai-on-high-skilled-work-evidence-from-three-field-experiments-with-software-developers/).

## Limits

What remains unmeasured is sustained engineering work: multi-file changes, maintenance, debugging, review and team coordination. The field experiments cover completed tasks in company settings, but they do not locate Copilot specifically, and no independent, non-GitHub/Microsoft field evidence on Copilot's effect on real-world engineering productivity appears in this evidence base. A credible real-world speedup figure would require independent field measurement of Copilot on extended project work, with a clear identification of the deployed tool.

**Fact-check:** 21 supported · 1 sources disagree

## Citations (6)

1. [\[2302.06590\] The Impact of AI on Developer Productivity: Evidence from GitHub Copilot](https://arxiv.org/abs/2302.06590) — arxiv.org
2. [\[2306.15033\] Sea Change in Software Development: Economic and Productivity Analysis of the AI-Powered Developer Lifecycle](https://arxiv.org/abs/2306.15033) — arxiv.org
3. [Quantifying GitHub Copilot’s impact on developer productivity and happiness (PDF)](https://arxiv.org/pdf/2302.06590) — arxiv.org
4. [Research: quantifying GitHub Copilot’s impact on developer productivity and happiness - The GitHub Blog](https://github.blog/2022-09-07-research-quantifying-github-copilots-impact-on-developer-productivity-and-happiness/) — github.blog
5. [Does GitHub Copilot improve code quality? Here’s what the data says - The GitHub Blog](https://github.blog/news-insights/research/does-github-copilot-improve-code-quality-heres-what-the-data-says/) — github.blog
6. [The Effects of Generative AI on High-Skilled Work: Evidence from Three Field Experiments with Software Developers - Microsoft Research](https://www.microsoft.com/en-us/research/publication/the-effects-of-generative-ai-on-high-skilled-work-evidence-from-three-field-experiments-with-software-developers/) — microsoft.com


**Model:** deepseek/deepseek-v4.1-flash-1214 via openrouter.ai

