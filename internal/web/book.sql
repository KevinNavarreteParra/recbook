-- One book, for its panel: the work, the recording the library would lend
-- (if any) with its availability and blurb, my relation to it, its tone,
-- and when I last finished it.
SELECT
    w.title,
    coalesce(w.author, ''),
    b.title_id,
    b.narrator,
    b.duration_min,
    coalesce(b.abridged, false),
    coalesce(b.available, false),
    b.wait_days,
    b.holds,
    b.availability_at,
    b.url,
    s.tier,
    tn.terms,
    tn.moods,
    ct.description,
    (SELECT max(h.happened_on) FROM history h WHERE h.work_id = w.work_id AND h.kind = 'finished') AS finished_on
FROM work w
LEFT JOIN borrowable b USING (work_id)
LEFT JOIN work_signal s USING (work_id)
LEFT JOIN work_tone tn USING (work_id)
LEFT JOIN catalog_title ct ON ct.library = b.library AND ct.title_id = b.title_id
WHERE w.work_id = $work_id
