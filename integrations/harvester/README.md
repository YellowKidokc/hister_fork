# AI link harvester

Describe a topic in plain English. DeepSeek writes the harvest plan (search terms,
keywords, concept tags, seed pages), then the script searches DuckDuckGo, OpenAlex,
arXiv and Semantic Scholar, grades links on the fringe-priority scale, and saves them.

```bash
pip install requests beautifulsoup4 psycopg2-binary
export DEEPSEEK_API_KEY=...        # platform.deepseek.com
export POSTGRES_PASSWORD=...       # never stored in the script
python harvester_ai.py "grace, especially anything with mathematics in it"
```

| Option                                                 | Meaning                                                                          |
| ------------------------------------------------------ | -------------------------------------------------------------------------------- |
| `--plan-only`                                          | Show and save the AI plan without harvesting (edit it, then rerun with `--plan`) |
| `--plan file.json`                                     | Rerun a saved plan; no AI call                                                   |
| `--engines duckduckgo,openalex,arxiv,semantic_scholar` | Which search sources to use                                                      |
| `--max 30` / `--terms 40`                              | Results per term per engine / number of AI search terms                          |
| `--no-db`                                              | Markdown only                                                                    |

**Crawlab:** set `TOPIC`, `DEEPSEEK_API_KEY` and `POSTGRES_PASSWORD` as environment
variables on the spider. It shares the existing `harvested_links` table, only adds a
nullable `topic` column, and skips URLs other spiders already collected.

**Nogon:** set `NOGON_URL` (and `NOGON_TOKEN` if the instance needs one) to also index
every A/A+ page in Nogon, labelled with the topic.

Tests (offline): `python -m unittest test_harvester_ai`
