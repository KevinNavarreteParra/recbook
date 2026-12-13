-- tone_tag: what a language model said about the tone of each text in
-- work_text (internal/tone). A cache like embedding: slow and paid for, so
-- kept per model and prompt version, keyed by the text, never rebuilt and
-- only added to. Each axis holds the probabilities of its three levels, low
-- to high, from the alternatives the model reported for the token it began
-- its answer with.
CREATE TABLE tone_tag (
    model     VARCHAR NOT NULL,   -- "Qwen/Qwen4-35B-A3B"
    provider  VARCHAR NOT NULL,   -- who ran it, "modal", or '' if the router chose
    prompt    VARCHAR NOT NULL,   -- tone.PromptVersion
    text_hash VARCHAR NOT NULL,
    pace      FLOAT[] NOT NULL,   -- slow, steady, fast
    weight    FLOAT[] NOT NULL,   -- light, mixed, heavy
    demand    FLOAT[] NOT NULL,   -- easy, moderate, demanding
    style     FLOAT[] NOT NULL,   -- commercial, upmarket, literary
    humor     FLOAT[] NOT NULL,   -- none, some, central
    violence  FLOAT[] NOT NULL,   -- none, some, graphic
    moods     VARCHAR[] NOT NULL, -- one to three
    guessed   VARCHAR[] NOT NULL, -- axes with no probabilities reported, whose level got them all
    answer    VARCHAR NOT NULL,   -- the model's JSON as it wrote it
    tagged_at TIMESTAMP NOT NULL,
    PRIMARY KEY (model, prompt, text_hash)
);

-- work_tone is derived (internal/tone's work_tone.sql, rebuilt by every
-- build). It's created empty here so that the queries joining it work on a
-- database built before there were tone tags.
CREATE TABLE work_tone (
    work_id  BIGINT,
    pace     DOUBLE,
    weight   DOUBLE,
    demand   DOUBLE,
    style    DOUBLE,
    humor    DOUBLE,
    violence DOUBLE,
    moods    VARCHAR[],
    terms    VARCHAR[]
);
