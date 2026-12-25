"""Offline tests: DeepSeek and search engines are stubbed; no network needed."""
import json
import os
import tempfile
import unittest
from unittest import mock

import harvester_ai as h

AI_REPLY = {
    'title': 'Grace and Mathematics',
    'search_terms': ['grace mathematics theology', 'grace information theory', 'Grace Mathematics Theology'],
    'fringe_boost_keywords': ['grace', 'isomorphism', 'information'],
    'mainstream_penalty_keywords': ['introduction to'],
    'concept_keywords': {'Grace Operator!': ['grace', 'unmerited favor'], 'bad': 'notalist'},
    'fringe_boost_domains': ['zygonjournal.org'],
    'direct_urls': ['https://plato.stanford.edu/entries/grace/', 'javascript:alert(1)'],
}


class FakeResp:
    def __init__(self, payload):
        self.payload = payload

    def raise_for_status(self):
        pass

    def json(self):
        return self.payload


class HarvesterTest(unittest.TestCase):
    def test_plan_is_normalized(self):
        with mock.patch.dict(os.environ, {'DEEPSEEK_API_KEY': 'k'}), \
             mock.patch.object(h.requests, 'post',
                               return_value=FakeResp({'choices': [{'message': {'content': json.dumps(AI_REPLY)}}]})) as post:
            plan = h.plan_with_deepseek('grace with mathematics')
        body = post.call_args.kwargs['json']
        self.assertEqual(body['response_format'], {'type': 'json_object'})
        self.assertIn('grace with mathematics', body['messages'][0]['content'])
        self.assertEqual(len(plan['search_terms']), 2)  # case-insensitive dedupe
        self.assertIn('grace_operator', plan['concept_keywords'])
        self.assertNotIn('bad', plan['concept_keywords'])
        self.assertIn('entropy_as_adversary', plan['concept_keywords'])  # base concepts kept
        self.assertEqual(plan['direct_urls'], ['https://plato.stanford.edu/entries/grace/'])

    def test_scoring_prefers_cross_domain_fringe(self):
        plan = h.normalize_plan(AI_REPLY, 'grace')
        fringe, g1, _ = h.score_link(plan, 'https://zygonjournal.org/x',
                                     'Grace as information: an isomorphism with entropy (1975 preprint)')
        plain, g2, _ = h.score_link(plan, 'https://nature.com/y', 'An introduction to algebra')
        self.assertGreater(fringe, plain)
        self.assertEqual(g1, 'A+')
        self.assertEqual(g2, 'D')

    def test_full_run_dedupes_and_writes(self):
        plan_file = tempfile.NamedTemporaryFile('w', suffix='.json', delete=False)
        json.dump({**AI_REPLY, 'topic': 'grace'}, plan_file)
        plan_file.close()
        hit = {'url': 'https://example.org/grace-entropy', 'title': 'Grace and entropy', 'snippet': 'coherence'}
        fake = mock.Mock(return_value=[hit, {'url': 'https://duckduckgo.com/y', 'title': 'skip'}])
        out = tempfile.mkdtemp()
        with mock.patch.dict(h.ENGINES, {'duckduckgo': fake, 'arxiv': fake}), \
             mock.patch.object(h, 'harvest_page_links', return_value=[hit]), \
             mock.patch.object(h, 'DELAY', 0):
            self.assertEqual(h.main(['--plan', plan_file.name, '--engines', 'duckduckgo,arxiv',
                                     '--no-db', '--out', out]), 0)
        md = open(os.path.join(out, 'grace_and_mathematics_links.md'), encoding='utf-8').read()
        self.assertEqual(md.count('example.org/grace-entropy'), 1)  # same URL once across engines
        self.assertNotIn('duckduckgo.com/y', md)
        self.assertTrue(os.path.exists(os.path.join(out, 'grace_and_mathematics_plan.json')))

    def test_domains_match_whole_hosts(self):
        self.assertTrue(h.on_domain('https://www.x.com/a', h.SKIP_DOMAINS))
        self.assertFalse(h.on_domain('https://www.vox.com/a', h.SKIP_DOMAINS))
        self.assertFalse(h.on_domain('https://example.org/?via=google.com', h.SKIP_DOMAINS))
        self.assertFalse(h.on_domain('https://knowledge.org/a', ['edge.org']))

    def test_push_keeps_utf8_pages_without_header_charset(self):
        page = h.requests.Response()
        page.status_code, page.encoding = 200, 'ISO-8859-1'
        page.headers['Content-Type'] = 'text/html'
        page._content = ('<meta charset="utf-8"><p>' + 'agapē, λόγος and χάρις. ' * 20).encode()
        row = {'url': 'https://example.org', 'title': 't', 'grade': 'A'}
        with mock.patch.dict(os.environ, {'NOGON_URL': 'http://nogon'}, clear=True), \
             mock.patch.object(h, 'DELAY', 0), \
             mock.patch.object(h.session, 'get', return_value=page), \
             mock.patch.object(h.requests, 'post', return_value=mock.Mock(ok=True)) as post:
            h.push_to_nogon([row], 'grace')
        self.assertIn('λόγος', post.call_args.kwargs['json']['html'])

    def test_missing_key_exits_cleanly(self):
        with mock.patch.dict(os.environ, {}, clear=True), self.assertRaises(SystemExit):
            h.plan_with_deepseek('x')


if __name__ == '__main__':
    unittest.main()
