package store

// retiredSchema drops what earlier versions kept and nothing reads any more.
const retiredSchema = `
DROP TABLE IF EXISTS events;
DROP TABLE IF EXISTS webhook;`
