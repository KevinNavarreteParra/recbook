-- The matched articles not fetched yet, each once however many works share
-- it. Those of books on my shelf come first: they're the seeds, so they
-- matter most if a run is cut short. Then those the library lends; a
-- matched work that's neither is skipped.
SELECT ww.article
FROM work_wiki ww
JOIN work w USING (work_id)
LEFT JOIN borrowable b USING (work_id)
WHERE ww.article NOT IN (SELECT article FROM wiki_article)
  AND (w.on_shelf OR b.work_id IS NOT NULL)
GROUP BY ww.article
ORDER BY bool_or(w.on_shelf) DESC, min(ww.work_id)
