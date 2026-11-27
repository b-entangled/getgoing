/* Full-text search over the guide's sections. Pure functions with no DOM
   access, so search_test.mjs can exercise them under Node. */
const GuideSearch = (() => {
  "use strict";

  /* Lower-case and strip diacritics, keeping the length equal to the
     input so match offsets also index the original text. */
  const fold = (s) => {
    let out = "";
    for (let i = 0; i < s.length; i++) {
      const c = s[i];
      if (c < "\u0080") { out += c.toLowerCase(); continue; }
      const f = c.normalize("NFKD").replace(/[̀-ͯ]/g, "").toLowerCase();
      out += f.length === 1 ? f : c;
    }
    return out;
  };

  /* shorthand readers type, mapped to what the text says */
  const aliases = { k8s: "kubernetes", txn: "transaction", db: "database" };

  const parseQuery = (q) => {
    const terms = [];
    const re = /"([^"]+)"|([^\s"]+)/g;
    let m;
    while ((m = re.exec(fold(q)))) {
      const text = (m[1] || m[2]).trim();
      if (text) terms.push({ text, phrase: Boolean(m[1]), alias: aliases[text] || "" });
    }
    return terms;
  };

  const isWordChar = (c) => c !== undefined && /[\p{L}\p{N}_]/u.test(c);

  /* How well needle occurs in hay: whole words, word prefixes, and
     mid-word hits. Short needles must start a word, or "go" would match
     "algorithm". */
  const occurrences = (hay, needle) => {
    const found = { word: 0, prefix: 0, inner: 0 };
    let i = hay.indexOf(needle);
    for (let n = 0; i >= 0 && n < 50; n++) {
      const startsWord = !isWordChar(hay[i - 1]) || !isWordChar(needle[0]);
      if (startsWord) {
        if (isWordChar(hay[i + needle.length])) found.prefix++;
        else found.word++;
      } else if (needle.length >= 4) {
        found.inner++;
      }
      i = hay.indexOf(needle, i + needle.length);
    }
    return found;
  };

  const strength = (o) => (o.word ? 1 : o.prefix ? 0.7 : o.inner ? 0.25 : 0);
  const count = (o) => o.word + o.prefix + o.inner;

  const buildIndex = (entries) => {
    const vocabulary = new Map();
    const rows = entries.map((e) => {
      const row = {
        entry: e,
        heading: fold(e.heading),
        title: fold(e.docTitle),
        text: fold(e.text),
        code: fold(e.code || ""),
      };
      for (const word of (row.heading + " " + row.text).match(/[a-z][a-z0-9]{3,}/g) || []) {
        vocabulary.set(word, (vocabulary.get(word) || 0) + 1);
      }
      return row;
    });
    return { rows, vocabulary };
  };

  const scoreTerm = (row, term) => {
    let best = 0;
    for (const needle of [term.text, term.alias]) {
      if (!needle) continue;
      const h = occurrences(row.heading, needle);
      const t = occurrences(row.title, needle);
      const b = occurrences(row.text, needle);
      const c = occurrences(row.code, needle);
      const s =
        strength(h) * 14 +
        strength(t) * 7 +
        strength(b) * (3 + Math.min(count(b), 8) * 0.6) +
        strength(c) * 1.5;
      best = Math.max(best, s);
    }
    return best;
  };

  /* A readable window of the original text around the densest matches. */
  const snippet = (entry, row, terms, width = 170) => {
    let source = entry.text;
    let hay = row.text;
    const has = (h) => terms.some((t) => h.includes(t.text) || (t.alias && h.includes(t.alias)));
    if (!has(hay) && has(row.code)) { source = entry.code; hay = row.code; }
    const hits = [];
    for (const t of terms) {
      for (const needle of [t.text, t.alias]) {
        if (!needle) continue;
        let i = hay.indexOf(needle);
        for (let n = 0; i >= 0 && n < 20; n++) {
          hits.push({ at: i, term: t.text });
          i = hay.indexOf(needle, i + needle.length);
        }
      }
    }
    let start = 0;
    let best = -1;
    for (const h of hits) {
      const from = Math.max(0, h.at - 50);
      const inside = hits.filter((x) => x.at >= from && x.at < from + width);
      const value = new Set(inside.map((x) => x.term)).size * 100 + inside.length;
      if (value > best) { best = value; start = from; }
    }
    if (start > 0) {
      const space = source.indexOf(" ", start);
      if (space >= 0 && space < start + 25) start = space + 1;
    }
    let end = Math.min(source.length, start + width);
    if (end < source.length) {
      const space = source.lastIndexOf(" ", end);
      if (space > start + width / 2) end = space;
    }
    const body = source.slice(start, end).replace(/\s+/g, " ").trim();
    return (start > 0 ? "…" : "") + body + (end < source.length ? "…" : "");
  };

  /* Every term must occur somewhere in a section (or its title). */
  const search = (index, query, { docId = "", limit = 30, perDoc = 4 } = {}) => {
    const terms = parseQuery(query);
    if (!terms.length) return { terms, total: 0, results: [] };
    const whole = fold(query).replace(/"/g, "").trim();
    const matched = [];
    const frequency = terms.map(() => 0);
    for (const row of index.rows) {
      if (docId && row.entry.docId !== docId) continue;
      const scores = terms.map((t) => scoreTerm(row, t));
      scores.forEach((s, i) => { if (s > 0) frequency[i]++; });
      if (scores.every((s) => s > 0)) matched.push({ row, scores });
    }
    const size = Math.max(index.rows.length, 1);
    /* rare terms say more about what the reader wants */
    const weight = frequency.map((f) => 1 + Math.log(1 + size / (1 + f)) / 3);
    const ranked = matched.map(({ row, scores }) => {
      let score = scores.reduce((sum, s, i) => sum + s * weight[i], 0);
      if (whole.length > 2) {
        if (row.heading === whole) score += 40;
        else if (row.heading.includes(whole)) score += 22;
        if (terms.length > 1 && row.text.includes(whole)) score += 10;
      }
      if (row.entry.level === 1) score += 4;
      else if (row.entry.level === 2) score += 2;
      return { row, score };
    });
    ranked.sort((a, b) => b.score - a.score);
    const used = new Map();
    const results = [];
    for (const { row, score } of ranked) {
      const n = used.get(row.entry.docId) || 0;
      if (!docId && n >= perDoc) continue;
      used.set(row.entry.docId, n + 1);
      results.push({ ...row.entry, score, snippet: snippet(row.entry, row, terms) });
      if (results.length >= limit) break;
    }
    return { terms, total: ranked.length, results };
  };

  /* Damerau-Levenshtein distance, abandoned once it exceeds max. */
  const distance = (a, b, max) => {
    if (Math.abs(a.length - b.length) > max) return max + 1;
    let before = [];
    let prev = Array.from({ length: b.length + 1 }, (_, j) => j);
    for (let i = 1; i <= a.length; i++) {
      const cur = [i];
      let low = i;
      for (let j = 1; j <= b.length; j++) {
        let d = Math.min(prev[j] + 1, cur[j - 1] + 1, prev[j - 1] + (a[i - 1] === b[j - 1] ? 0 : 1));
        if (i > 1 && j > 1 && a[i - 1] === b[j - 2] && a[i - 2] === b[j - 1]) {
          d = Math.min(d, before[j - 2] + 1);
        }
        cur[j] = d;
        low = Math.min(low, d);
      }
      if (low > max) return max + 1;
      before = prev;
      prev = cur;
    }
    return prev[b.length];
  };

  /* "Did you mean": replace terms that occur nowhere with the closest,
     most common word. Returns "" when there is nothing to offer. */
  const suggest = (index, query) => {
    let changed = false;
    const words = parseQuery(query).map((t) => {
      const original = t.phrase ? '"' + t.text + '"' : t.text;
      if (t.phrase || t.text.length < 4 || index.rows.some((r) => scoreTerm(r, t) > 0)) return original;
      const max = t.text.length >= 7 ? 2 : 1;
      let best = "";
      let bestKey = Infinity;
      for (const [word, freq] of index.vocabulary) {
        const d = distance(t.text, word, max);
        if (d > max) continue;
        const key = d * 1e6 - freq;
        if (key < bestKey) { bestKey = key; best = word; }
      }
      if (!best) return original;
      changed = true;
      return best;
    });
    return changed ? words.join(" ") : "";
  };

  /* Non-overlapping [start, end) ranges of any term within text. */
  const matchRanges = (text, terms) => {
    const hay = fold(text);
    const ranges = [];
    for (const t of terms) {
      for (const needle of [t.text, t.alias]) {
        if (!needle) continue;
        let i = hay.indexOf(needle);
        while (i >= 0) {
          if (needle.length >= 4 || !isWordChar(hay[i - 1])) ranges.push([i, i + needle.length]);
          i = hay.indexOf(needle, i + needle.length);
        }
      }
    }
    ranges.sort((a, b) => a[0] - b[0]);
    const merged = [];
    for (const r of ranges) {
      const last = merged[merged.length - 1];
      if (last && r[0] <= last[1]) last[1] = Math.max(last[1], r[1]);
      else merged.push(r.slice());
    }
    return merged;
  };

  return { fold, parseQuery, buildIndex, search, suggest, matchRanges };
})();

if (typeof module !== "undefined") module.exports = GuideSearch;
