"""
Theophysics AI Link Harvester
=============================
Type a research topic in plain English. DeepSeek turns it into a full harvest
plan (search terms, fringe/mainstream keywords, concept tags, seed URLs), then
the harvester searches several engines, grades every link with the
fringe-priority scale, and writes results to PostgreSQL + Markdown.

    python harvester_ai.py "grace, especially anything with mathematics in it"
    python harvester_ai.py "grace + mathematics" --engines duckduckgo,openalex,arxiv --max 40
    python harvester_ai.py "grace + mathematics" --plan-only      # see the plan, harvest nothing
    python harvester_ai.py --plan saved_plan.json                 # rerun a saved plan, no AI call

In Crawlab, set the TOPIC environment variable instead of passing an argument.

Safe alongside existing Crawlab spiders: it writes to the same harvested_links
table, only ADDs a nullable `topic` column, and skips URLs already present.

Environment:
  DEEPSEEK_API_KEY   required unless --plan is given
  DEEPSEEK_MODEL     default deepseek-chat
  POSTGRES_HOST/PORT/DB/USER/PASSWORD   (no password is stored in this file)
  NOGON_URL, NOGON_TOKEN   optional: push A/A+ links into Nogon, labelled by topic

Grading (higher = less mainstream):
  A+ 90-100 fringe/heterodox, interdisciplinary   A 80-89 non-mainstream, cross-domain
  B  70-79  edge of mainstream                    C 60-69 standard academic
  D  <60    textbook/establishment
"""

import argparse
import json
import os
import re
import sys
import time
from datetime import datetime
from urllib.parse import parse_qs, quote_plus, urljoin, urlparse

import requests
from bs4 import BeautifulSoup

try:  # Crawlab is optional; outside it, save_item is a no-op.
    from crawlab import save_item
except Exception:  # noqa: BLE001
    def save_item(item):
        pass

try:
    import psycopg2
except Exception:  # noqa: BLE001
    psycopg2 = None

DEEPSEEK_URL = os.environ.get('DEEPSEEK_URL', 'https://api.deepseek.com/chat/completions')
DEEPSEEK_MODEL = os.environ.get('DEEPSEEK_MODEL', 'deepseek-chat')
DELAY = float(os.environ.get('HARVEST_DELAY', '2'))

session = requests.Session()
session.headers.update({
    'User-Agent': 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 '
                  '(KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36',
    'Accept': 'text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8',
    'Accept-Language': 'en-US,en;q=0.9',
})

# Always-on Theophysics concepts; the AI plan adds topic-specific ones on top.
BASE_CONCEPTS = {
    'master_equation': ['master equation', 'unified equation', 'governing equation'],
    'cross_domain_isomorphism': ['isomorphism', 'structural identity', 'cross-domain',
                                 'homomorphism', 'correspondence'],
    'information_as_substrate': ['information is physical', 'it from bit', 'digital physics',
                                 'landauer', 'wheeler'],
    'consciousness_as_variable': ['consciousness', 'observer', 'measurement problem',
                                  'hard problem', 'integrated information'],
    'entropy_as_adversary': ['entropy', 'second law', 'thermodynamic', 'irreversibility'],
    'conservation_of_coherence': ['coherence', 'entanglement', 'decoherence'],
}
BASE_FRINGE_DOMAINS = ['fqxi.org', 'vixra.org', 'edge.org', 'santafe.edu', 'scientificexploration.org',
                       'process.org', 'cosmosandhistory.org', 'neuroquantology.com', 'zygonjournal.org',
                       'philpapers.org']
BASE_MAINSTREAM_DOMAINS = ['nature.com', 'science.org', 'aps.org']
SKIP_DOMAINS = ['duckduckgo.com', 'google.com', 'facebook.com', 'twitter.com', 'x.com',
                'instagram.com', 'pinterest.com', 'amazon.com']

PLAN_PROMPT = """You plan web research harvests for a framework that unifies physics, \
information theory, mathematics and Christian theology (Theophysics). The researcher \
wants unusual, interdisciplinary, buried, or heterodox sources ranked ABOVE mainstream \
textbook material, while still collecting mainstream and skeptical sources.

Research request: {topic}

Return ONLY a JSON object with these keys:
- "title": short name for this harvest (max 6 words)
- "search_terms": {n_terms} diverse search queries. Cover: core definitions; formal/\
mathematical treatments; cross-domain bridges (physics, information theory, game theory, \
thermodynamics, logic); historical theologians; contemporary academic work; obscure or \
heterodox angles; and skeptical critiques. Each query 3-8 words, no quotes or operators.
- "fringe_boost_keywords": 15-25 lowercase words/phrases that mark a valuable unusual source
- "mainstream_penalty_keywords": 5-10 lowercase phrases marking generic/introductory material
- "concept_keywords": object mapping 4-8 snake_case concept names to 3-6 lowercase match phrases
- "fringe_boost_domains": up to 10 domains likely to host heterodox or interdisciplinary work
- "direct_urls": up to 12 real, stable index/listing pages worth crawling for links \
(e.g. Stanford Encyclopedia entries, PhilPapers categories, journal archives). Only URLs \
you are confident exist."""


# ------------------------------------------------------------------ AI planning

def plan_with_deepseek(topic, n_terms=40):
    key = os.environ.get('DEEPSEEK_API_KEY')
    if not key:
        sys.exit('DEEPSEEK_API_KEY is not set (or pass --plan plan.json).')
    resp = requests.post(
        DEEPSEEK_URL,
        headers={'Authorization': f'Bearer {key}', 'Content-Type': 'application/json'},
        json={
            'model': DEEPSEEK_MODEL,
            'messages': [{'role': 'user', 'content': PLAN_PROMPT.format(topic=topic, n_terms=n_terms)}],
            'response_format': {'type': 'json_object'},
            'temperature': 0.7,
        },
        timeout=120,
    )
    resp.raise_for_status()
    content = resp.json()['choices'][0]['message']['content']
    return normalize_plan(json.loads(content), topic)


def normalize_plan(raw, topic):
    """Coerce an AI (or hand-written) plan into a safe, complete shape."""
    def strs(value, limit):
        if not isinstance(value, list):
            return []
        out, seen = [], set()
        for v in value:
            if isinstance(v, str) and v.strip() and v.strip().lower() not in seen:
                seen.add(v.strip().lower())
                out.append(v.strip())
        return out[:limit]

    concepts = dict(BASE_CONCEPTS)
    if isinstance(raw.get('concept_keywords'), dict):
        for name, words in raw['concept_keywords'].items():
            words = [w.lower() for w in strs(words, 10)]
            if isinstance(name, str) and words:
                concepts[re.sub(r'\W+', '_', name.lower()).strip('_')] = words
    plan = {
        'topic': topic,
        'title': (raw.get('title') or topic)[:80] if isinstance(raw.get('title'), str) else topic[:80],
        'search_terms': strs(raw.get('search_terms'), 120),
        'fringe_boost_keywords': [w.lower() for w in strs(raw.get('fringe_boost_keywords'), 40)],
        'mainstream_penalty_keywords': [w.lower() for w in strs(raw.get('mainstream_penalty_keywords'), 20)]
        or ['textbook', 'introduction to', 'undergraduate', 'handbook'],
        'concept_keywords': concepts,
        'fringe_boost_domains': strs(raw.get('fringe_boost_domains'), 20) + BASE_FRINGE_DOMAINS,
        'mainstream_penalty_domains': BASE_MAINSTREAM_DOMAINS,
        'direct_urls': [u for u in strs(raw.get('direct_urls'), 20) if u.startswith(('http://', 'https://'))],
    }
    if not plan['search_terms']:
        plan['search_terms'] = [topic]
    return plan


# ------------------------------------------------------------------ scoring

def on_domain(url, domains):
    """True when the URL's host is one of the domains or a subdomain of it."""
    host = (urlparse(url).hostname or '').lower()
    return any(host == d or host.endswith('.' + d)
               for d in (d.lower().strip().removeprefix('www.') for d in domains) if d)


def score_link(plan, url, title, snippet=''):
    text = f'{title} {snippet} {url}'.lower()
    score = 50
    if on_domain(url, plan['fringe_boost_domains']):
        score += 15
    if on_domain(url, plan['mainstream_penalty_domains']):
        score -= 10
    score += min(sum(kw in text for kw in plan['fringe_boost_keywords']) * 3, 30)
    score -= min(sum(kw in text for kw in plan['mainstream_penalty_keywords']) * 5, 20)
    concepts = match_concepts(plan, text)
    score += 15 if len(concepts) >= 2 else 5 if concepts else 0
    if any(x in text for x in ('preprint', 'working paper', 'arxiv', 'vixra', 'fqxi')):
        score += 5
    year = re.search(r'\b(19[5-9]\d|200[0-5])\b', text)
    if year:
        score += 10 if int(year.group(1)) < 1980 else 5
    score = max(0, min(100, score))
    return score, grade(score), concepts


def grade(score):
    return 'A+' if score >= 90 else 'A' if score >= 80 else 'B' if score >= 70 else 'C' if score >= 60 else 'D'


def match_concepts(plan, text_lower):
    return {k: hits for k, words in plan['concept_keywords'].items()
            if (hits := [w for w in words if w in text_lower])}


# ------------------------------------------------------------------ engines

def search_duckduckgo(term, limit):
    out = []
    resp = session.post('https://html.duckduckgo.com/html/', data={'q': term}, timeout=30)
    soup = BeautifulSoup(resp.text, 'html.parser')
    for body in soup.select('.result__body'):
        a = body.select_one('.result__a')
        if not a:
            continue
        href = a.get('href', '')
        if 'uddg=' in href:  # DDG wraps outbound links
            href = parse_qs(urlparse(href).query).get('uddg', [href])[0]
        snip = body.select_one('.result__snippet')
        out.append({'url': href, 'title': a.get_text(strip=True),
                    'snippet': snip.get_text(strip=True) if snip else ''})
        if len(out) >= limit:
            break
    return out


def search_openalex(term, limit):
    resp = session.get('https://api.openalex.org/works',
                       params={'search': term, 'per_page': min(limit, 200)}, timeout=30)
    resp.raise_for_status()
    out = []
    for w in resp.json().get('results', []):
        url = w.get('doi') or (w.get('primary_location') or {}).get('landing_page_url') or w.get('id')
        if url:
            out.append({'url': url, 'title': w.get('title') or '', 'snippet': '',
                        'year': w.get('publication_year'), 'citations': w.get('cited_by_count')})
    return out


def search_arxiv(term, limit):
    resp = session.get('https://export.arxiv.org/api/query',
                       params={'search_query': f'all:{term}', 'max_results': limit}, timeout=30)
    soup = BeautifulSoup(resp.text, 'html.parser')  # Atom feed; html.parser needs no lxml
    out = []
    for e in soup.find_all('entry'):
        link = e.find('id')
        if link:
            out.append({'url': link.get_text(strip=True),
                        'title': (e.find('title').get_text(' ', strip=True) if e.find('title') else ''),
                        'snippet': (e.find('summary').get_text(' ', strip=True)[:500] if e.find('summary') else '')})
    return out


def search_semantic_scholar(term, limit):
    for attempt in range(3):
        resp = session.get('https://api.semanticscholar.org/graph/v1/paper/search',
                           params={'query': term, 'limit': min(limit, 100),
                                   'fields': 'title,url,abstract,year,citationCount'}, timeout=30)
        if resp.status_code != 429:
            break
        time.sleep(30 * (attempt + 1))
    resp.raise_for_status()
    return [{'url': p.get('url') or '', 'title': p.get('title') or '',
             'snippet': (p.get('abstract') or '')[:500], 'year': p.get('year'),
             'citations': p.get('citationCount')} for p in resp.json().get('data', [])]


ENGINES = {'duckduckgo': search_duckduckgo, 'openalex': search_openalex,
           'arxiv': search_arxiv, 'semantic_scholar': search_semantic_scholar}


def harvest_page_links(page_url):
    resp = session.get(page_url, timeout=30)
    soup = BeautifulSoup(resp.text, 'html.parser')
    out = []
    for a in soup.find_all('a', href=True):
        href, text = a['href'], a.get_text(strip=True)
        if href.startswith(('#', 'javascript:', 'mailto:')) or len(text) < 5:
            continue
        full = urljoin(page_url, href)
        if full.startswith('http'):
            out.append({'url': full, 'title': text, 'snippet': '', 'found_on_page': page_url})
    return out


# ------------------------------------------------------------------ storage

class Store:
    """PostgreSQL sink that coexists with the Crawlab spiders' harvested_links table."""

    def __init__(self, enabled):
        self.conn = None
        if not enabled:
            return
        if psycopg2 is None:
            print('[DB] psycopg2 not installed; continuing without PostgreSQL')
            return
        if not os.environ.get('POSTGRES_PASSWORD'):
            print('[DB] POSTGRES_PASSWORD not set; continuing without PostgreSQL')
            return
        self.conn = psycopg2.connect(
            host=os.environ.get('POSTGRES_HOST', '192.168.1.177'),
            port=int(os.environ.get('POSTGRES_PORT', '2665')),
            dbname=os.environ.get('POSTGRES_DB', 'crawlab_data'),
            user=os.environ.get('POSTGRES_USER', 'root'),
            password=os.environ['POSTGRES_PASSWORD'],
            connect_timeout=15,
        )
        with self.conn, self.conn.cursor() as cur:
            cur.execute("""CREATE TABLE IF NOT EXISTS harvested_links (
                id SERIAL PRIMARY KEY, url TEXT NOT NULL, title TEXT, source_category TEXT,
                source_name TEXT, found_on_page TEXT, concepts_matched TEXT, link_text TEXT,
                discovery_date TIMESTAMP DEFAULT NOW(), scraped BOOLEAN DEFAULT FALSE,
                priority INTEGER DEFAULT 5, fringe_score INTEGER DEFAULT 50, grade TEXT DEFAULT 'C',
                search_term TEXT, engine TEXT, notes TEXT, pillar_tag TEXT)""")
            cur.execute('ALTER TABLE harvested_links ADD COLUMN IF NOT EXISTS topic TEXT')
            cur.execute('CREATE INDEX IF NOT EXISTS idx_harvested_url ON harvested_links(url)')
        print('[DB] Connected')

    def exists(self, url):
        if not self.conn:
            return False
        with self.conn.cursor() as cur:
            cur.execute('SELECT 1 FROM harvested_links WHERE url = %s LIMIT 1', (url,))
            return cur.fetchone() is not None

    def insert(self, row):
        if not self.conn:
            return
        try:
            with self.conn, self.conn.cursor() as cur:
                cur.execute("""INSERT INTO harvested_links
                    (url, title, source_category, source_name, found_on_page, concepts_matched,
                     link_text, search_term, engine, priority, fringe_score, grade, notes, topic)
                    VALUES (%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s,%s)""",
                    (row['url'], row['title'], row['source_category'], row['source_name'],
                     row['found_on_page'], row['concepts_matched'], row['title'], row['search_term'],
                     row['engine'], row['priority'], row['fringe_score'], row['grade'],
                     row['notes'], row['topic']))
        except Exception as e:  # noqa: BLE001
            print(f'  [DB] insert error: {e}')


def push_to_nogon(rows, label):
    """Optionally index top links in Nogon, labelled with the topic, for the dossier view."""
    base, token = os.environ.get('NOGON_URL'), os.environ.get('NOGON_TOKEN')
    if not base:
        return
    headers = {'Content-Type': 'application/json', 'Origin': base.rstrip('/')}
    if token:
        headers['X-Access-Token'] = token
    sent = 0
    for r in rows:
        if r['grade'] not in ('A+', 'A'):
            continue
        try:
            page = session.get(r['url'], timeout=30)
            if not page.ok or 'html' not in page.headers.get('Content-Type', ''):
                continue  # Nogon needs the page body; PDFs and failures are left in Postgres.
            if 'charset' not in page.headers.get('Content-Type', '').lower():
                page.encoding = page.apparent_encoding  # requests would assume Latin-1
            resp = requests.post(base.rstrip('/') + '/api/add', headers=headers, timeout=60,
                                 json={'url': r['url'], 'title': r['title'], 'html': page.text,
                                       'label': label})
            sent += resp.ok
        except requests.RequestException:
            pass
        time.sleep(DELAY)
    print(f'[Nogon] queued {sent} A/A+ links under label "{label}"')


# ------------------------------------------------------------------ output

def write_markdown(plan, rows, path):
    rows = sorted(rows, key=lambda r: r['fringe_score'], reverse=True)
    lines = [f"# Harvest: {plan['title']}", '',
             f"**Request:** {plan['topic']}  ",
             f"**Generated:** {datetime.now():%Y-%m-%d %H:%M}  ",
             f"**Links:** {len(rows)}", '', '## Grade distribution', '']
    for g in ('A+', 'A', 'B', 'C', 'D'):
        n = sum(r['grade'] == g for r in rows)
        if n:
            lines.append(f'- **{g}**: {n}')
    lines += ['', '## Search terms used', ''] + [f'- {t}' for t in plan['search_terms']] + ['']
    current = None
    for r in rows:
        if r['grade'] != current:
            current = r['grade']
            lines += ['---', '', f'## Grade {current}', '']
        lines.append(f"### [{r['title'] or 'Untitled'}]({r['url']})")
        lines.append(f"**Score:** {r['fringe_score']} | **Engine:** {r['engine']} | *via* {r['search_term']}")
        if r['concepts_matched']:
            lines.append(f"**Concepts:** {r['concepts_matched']}")
        if r['snippet']:
            lines.append(f"> {r['snippet'][:300]}")
        lines.append('')
    with open(path, 'w', encoding='utf-8') as f:
        f.write('\n'.join(lines))
    print(f'[MD] {path}')


# ------------------------------------------------------------------ main

def harvest(plan, engines, per_term, store):
    rows, seen = [], set()

    def consider(result, term, engine):
        url = (result.get('url') or '').strip()
        if not url.startswith('http') or url in seen:
            return
        if on_domain(url, SKIP_DOMAINS) or '//www.youtube.com/results' in url:
            return
        seen.add(url)
        if store.exists(url):
            return
        score, g, concepts = score_link(plan, url, result.get('title', ''), result.get('snippet', ''))
        row = {
            'url': url, 'title': result.get('title', ''), 'snippet': result.get('snippet', ''),
            'source_category': 'direct_harvest' if engine == 'direct' else 'search_result',
            'source_name': urlparse(url).netloc, 'found_on_page': result.get('found_on_page', ''),
            'concepts_matched': ', '.join(f"{k}: {'; '.join(v)}" for k, v in concepts.items()),
            'search_term': term, 'engine': engine, 'fringe_score': score, 'grade': g,
            'priority': 1 if score >= 80 else 3 if score >= 60 else 5,
            'notes': f"Year: {result.get('year', 'N/A')}, Citations: {result.get('citations', 'N/A')}",
            'topic': plan['title'],
        }
        store.insert(row)
        save_item(row)
        rows.append(row)

    total = len(plan['search_terms']) * len(engines)
    step = 0
    for term in plan['search_terms']:
        for name in engines:
            step += 1
            try:
                results = ENGINES[name](term, per_term)
            except Exception as e:  # noqa: BLE001
                print(f'[{step}/{total}] {name} "{term}": error {e}')
                results = []
            before = len(rows)
            for r in results:
                consider(r, term, name)
            print(f'[{step}/{total}] {name} "{term}": {len(results)} found, {len(rows) - before} new')
            time.sleep(DELAY)
    for url in plan['direct_urls']:
        try:
            results = harvest_page_links(url)
        except Exception as e:  # noqa: BLE001
            print(f'[direct] {url}: error {e}')
            continue
        before = len(rows)
        for r in results:
            consider(r, 'direct_url', 'direct')
        print(f'[direct] {url}: {len(results)} links, {len(rows) - before} new')
        time.sleep(DELAY)
    return rows


def main(argv=None):
    p = argparse.ArgumentParser(description='AI-planned Theophysics link harvester')
    p.add_argument('topic', nargs='?', default=os.environ.get('TOPIC'), help='research request in plain English')
    p.add_argument('--engines', default=os.environ.get('ENGINES', 'duckduckgo,openalex,arxiv'),
                   help=f'comma list from: {",".join(ENGINES)}')
    p.add_argument('--max', type=int, default=int(os.environ.get('MAX_PER_TERM', '30')), help='results per term per engine')
    p.add_argument('--terms', type=int, default=40, help='how many search terms to ask the AI for')
    p.add_argument('--plan', help='use a saved plan JSON instead of calling DeepSeek')
    p.add_argument('--plan-only', action='store_true', help='print and save the plan, then stop')
    p.add_argument('--no-db', action='store_true', help='skip PostgreSQL')
    p.add_argument('--out', default=os.environ.get('OUTPUT_DIR', '.'), help='output directory')
    a = p.parse_args(argv)

    engines = [e.strip() for e in a.engines.split(',') if e.strip()]
    unknown = [e for e in engines if e not in ENGINES]
    if unknown:
        sys.exit(f'Unknown engine(s): {unknown}. Choose from {list(ENGINES)}')

    if a.plan:
        with open(a.plan, encoding='utf-8') as f:
            raw = json.load(f)
        plan = normalize_plan(raw, raw.get('topic') or a.topic or 'saved plan')
    elif a.topic:
        print(f'[AI] Planning harvest for: {a.topic}')
        plan = plan_with_deepseek(a.topic, a.terms)
    else:
        sys.exit('Give a topic, set TOPIC, or pass --plan plan.json')

    os.makedirs(a.out, exist_ok=True)
    slug = re.sub(r'[^a-z0-9]+', '_', plan['title'].lower()).strip('_')[:60] or 'harvest'
    plan_path = os.path.join(a.out, f'{slug}_plan.json')
    with open(plan_path, 'w', encoding='utf-8') as f:
        json.dump(plan, f, indent=2)
    print(f"[AI] Plan '{plan['title']}': {len(plan['search_terms'])} terms, "
          f"{len(plan['direct_urls'])} seed URLs -> {plan_path}")
    if a.plan_only:
        print(json.dumps(plan, indent=2))
        return 0

    store = Store(enabled=not a.no_db)
    rows = harvest(plan, engines, a.max, store)
    write_markdown(plan, rows, os.path.join(a.out, f'{slug}_links.md'))
    push_to_nogon(rows, plan['title'])
    counts = {g: sum(r['grade'] == g for r in rows) for g in ('A+', 'A', 'B', 'C', 'D')}
    print(f'[DONE] {len(rows)} new links | ' + ' '.join(f'{g}:{n}' for g, n in counts.items() if n))
    return 0


if __name__ == '__main__':
    sys.exit(main())
