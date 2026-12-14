-- The author of a book I've finished most others by, and how many: "I've
-- finished 4 others by John le Carré".
SELECT a.name, count(DISTINCT other.work_id) AS finished
FROM author_work aw
JOIN author a USING (author_id)
JOIN author_work other ON other.author_id = aw.author_id AND other.work_id <> aw.work_id
JOIN work_signal s ON s.work_id = other.work_id AND s.finished
WHERE aw.work_id = $work_id
GROUP BY a.name
ORDER BY finished DESC, a.name
LIMIT 1
