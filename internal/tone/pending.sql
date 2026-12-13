-- The texts in work_text that $model hasn't tagged under prompt $prompt,
-- each once however many works share it, with what the model is told about
-- the book: the work's title and author, its subjects, and how long its
-- recording runs. Subjects are the library's, or my shelf's for a book it
-- doesn't carry; the length is the recording the library offers, or the
-- longest it lists. Texts of shelf works come first, as in embed: they're
-- the seeds, so they matter most if a run is cut short.
WITH todo AS (
    SELECT t.text_hash, t.text, t.work_id, w.title, w.author, w.on_shelf
    FROM work_text t
    JOIN work w USING (work_id)
    WHERE t.text_hash NOT IN (SELECT text_hash FROM tone_tag WHERE model = $model AND prompt = $prompt)
    QUALIFY row_number() OVER (PARTITION BY t.text_hash ORDER BY w.on_shelf DESC, t.work_id) = 1
),
catalog AS (
    SELECT wr.work_id, ct.subjects, ct.duration_min, ct.format
    FROM todo
    JOIN work_record wr USING (work_id)
    JOIN catalog_title ct ON wr.ref = 'catalog:' || ct.library || ':' || ct.title_id
),
catalog_subjects AS (
    SELECT work_id, list_sort(list(DISTINCT s.name)) AS subjects
    FROM catalog, unnest(subjects) AS u(s)
    GROUP BY work_id
),
shelf_subjects AS (
    SELECT wr.work_id, list_sort(list(DISTINCT trim(u.s))) AS subjects
    FROM todo
    JOIN work_record wr USING (work_id)
    JOIN shelf_item si ON wr.ref = si.source || ':' || si.item_id,
         unnest(si.subjects) AS u(s)
    GROUP BY wr.work_id
),
length AS (
    SELECT work_id, max(duration_min) AS duration_min
    FROM catalog
    WHERE format = 'audiobook'
    GROUP BY work_id
)
SELECT
    t.text_hash, t.text, t.title, t.author,
    coalesce(cs.subjects, ss.subjects, []) AS subjects,
    coalesce(b.duration_min, l.duration_min) AS duration_min
FROM todo t
LEFT JOIN catalog_subjects cs USING (work_id)
LEFT JOIN shelf_subjects ss USING (work_id)
LEFT JOIN borrowable b USING (work_id)
LEFT JOIN length l USING (work_id)
ORDER BY t.on_shelf DESC, t.work_id
