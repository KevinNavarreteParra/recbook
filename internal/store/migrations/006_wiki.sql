-- The plot view's caches (internal/wiki): the books Wikidata knows to
-- have an English Wikipedia article, and those articles' text. Like
-- description_lookup, they're caches of slow work, kept across rebuilds.
-- wiki_book is replaced whole whenever the list is fetched again;
-- wiki_article is only added to, and keeps "no such article" too, so it
-- isn't asked again.

-- wiki_book: one row per Wikidata item with an author and an English
-- Wikipedia article: novels, plays, poems, treatises, essays.
CREATE TABLE wiki_book (
    item       VARCHAR PRIMARY KEY,  -- Wikidata id: 'Q183157'
    article    VARCHAR NOT NULL,     -- its English Wikipedia article: 'The Brothers Karamazov'
    titles     VARCHAR[] NOT NULL,   -- its English label, then its English aliases
    authors    VARCHAR[] NOT NULL,   -- its authors' English labels and aliases
    first_year INTEGER,              -- the earliest year it was published or written; negative is BCE
    fetched_at TIMESTAMP NOT NULL
);

-- wiki_article: an article's text as Wikipedia served it: plain text, its
-- headings written "== Plot ==".
CREATE TABLE wiki_article (
    article    VARCHAR PRIMARY KEY,  -- as asked for (wiki_book.article)
    fetched_at TIMESTAMP NOT NULL,
    revision   BIGINT,               -- NULL when there's no such article
    text       VARCHAR               -- NULL when there's no such article
);

-- The derived tables are rebuilt by every build (internal/wiki and
-- internal/embed). They're created empty here so that the queries joining
-- them work on a database built before there were plots.
CREATE TABLE work_wiki (
    work_id    BIGINT,
    item       VARCHAR,
    article    VARCHAR,
    first_year INTEGER,
    matched_by VARCHAR
);
CREATE TABLE work_plot (
    work_id    BIGINT,
    article    VARCHAR,
    kind       VARCHAR,
    text       VARCHAR,
    text_hash  VARCHAR,
    first_year INTEGER
);
CREATE TABLE plot_vector (
    work_id BIGINT,
    model   VARCHAR,
    vector  FLOAT[]
);
