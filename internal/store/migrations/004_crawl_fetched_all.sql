-- crawl.fetched_all: the crawl fetched every title's full record, not only
-- new titles' (crawl --full, or a first crawl, when every title is new).
-- The nightly job makes one crawl in a while a full one, so changed
-- descriptions, series and editions reach titles already stored. Crawls
-- from before this column count as not full, so the first crawl due after
-- it is a full one.
ALTER TABLE crawl ADD COLUMN fetched_all BOOLEAN DEFAULT false;
