-- The books the map places: every book I've finished, and every backlog
-- book (owned or wanted, unfinished) the library has, each with its
-- content vector and its authors (internal/authors), each under one
-- spelling. A finished book's year is that of its latest finish.
SELECT
    w.work_id,
    w.title,
    coalesce(w.author, '') AS author,
    (SELECT list(a.name ORDER BY a.name) FROM author_work aw JOIN author a USING (author_id)
     WHERE aw.work_id = w.work_id) AS people,
    s.finished,
    NOT s.finished AND s.tier IN ('T4', 'T5') AND b.work_id IS NOT NULL AS backlog,
    coalesce(b.available, false) AS available,
    (SELECT max(h.happened_on) FROM history h WHERE h.work_id = w.work_id AND h.kind = 'finished') AS finished_on,
    v.vector
FROM work_signal s
JOIN work w USING (work_id)
JOIN work_vector v ON v.work_id = w.work_id AND v.model = $model
LEFT JOIN borrowable b ON b.work_id = w.work_id
WHERE s.finished OR (s.tier IN ('T4', 'T5') AND b.work_id IS NOT NULL)
ORDER BY w.work_id
