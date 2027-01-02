### Changed
- Continuous integration now re-runs a run once when GitHub's hosted runner disappeared under a job, which showed up as a lint job ending in "The runner has received a shutdown signal" or hanging for 55 minutes. A run with a real failure is left alone.
