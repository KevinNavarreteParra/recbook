-- work_tone: each work's tone (internal/tone), from its text's tags by
-- $model under prompt $prompt. Rebuilt by every build, since works are
-- renumbered, and after every tone run.
--
-- An axis's score is the probability of its top level less that of its
-- bottom one, from -1 to 1: the expected level, on a scale from -1 to 1. A
-- score at least $threshold from 0 earns the axis's term: a book is "fast"
-- when the model thinks fast likelier than slow by that much. The terms
-- must match tone.Axes (tone_test.go checks).
CREATE OR REPLACE TABLE work_tone AS
WITH scored AS (
    SELECT
        t.work_id,
        (g.pace[3] - g.pace[1])::DOUBLE         AS pace,
        (g.weight[3] - g.weight[1])::DOUBLE     AS weight,
        (g.demand[3] - g.demand[1])::DOUBLE     AS demand,
        (g.style[3] - g.style[1])::DOUBLE       AS style,
        (g.humor[3] - g.humor[1])::DOUBLE       AS humor,
        (g.violence[3] - g.violence[1])::DOUBLE AS violence,
        g.moods
    FROM work_text t
    JOIN tone_tag g ON g.text_hash = t.text_hash
                   AND g.model = getvariable('model')
                   AND g.prompt = getvariable('prompt')
)
SELECT
    *,
    list_filter([
        CASE WHEN pace     <= -getvariable('threshold') THEN 'slow'       WHEN pace     >= getvariable('threshold') THEN 'fast' END,
        CASE WHEN weight   <= -getvariable('threshold') THEN 'light'      WHEN weight   >= getvariable('threshold') THEN 'heavy' END,
        CASE WHEN demand   <= -getvariable('threshold') THEN 'easy'       WHEN demand   >= getvariable('threshold') THEN 'demanding' END,
        CASE WHEN style    <= -getvariable('threshold') THEN 'commercial' WHEN style    >= getvariable('threshold') THEN 'literary' END,
        CASE                                                              WHEN humor    >= getvariable('threshold') THEN 'funny' END,
        CASE WHEN violence <= -getvariable('threshold') THEN 'nonviolent' WHEN violence >= getvariable('threshold') THEN 'violent' END
    ], lambda x: x IS NOT NULL) AS terms
FROM scored
ORDER BY work_id;
