-- The backlog in numbers, for the Tonight page's sub-line: books I own or
-- want and haven't finished, how many the library has, how many it can
-- lend now and within two weeks, and when it last said so.
SELECT
    count(b.work_id) AS in_library,
    count(*) FILTER (b.available) AS free,
    count(*) FILTER (NOT b.available AND b.wait_days <= 14) AS soon,
    count(*) FILTER (b.work_id IS NULL) AS not_in_library,
    max(b.availability_at) AS as_of
FROM work_signal s
LEFT JOIN borrowable b USING (work_id)
WHERE s.tier IN ('T4', 'T5')
