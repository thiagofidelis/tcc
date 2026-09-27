db = db.getSiblingDB(process.env.MONGO_INITDB_DATABASE);

db.account_statements.createIndex(
  { account_id: 1 },
  {
    name: 'account_id_unique',
    unique: true,
  },
);
