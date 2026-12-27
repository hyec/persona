package db

// todosTable is the table that holds every to-do, tasks and personal items alike. It is the only place that spells the
// name: every query of the table is built in this package from the constant, so the storage split (#34278) changes the
// table behind one name. archguard's TestTodosTableStaysInDB keeps queries of it out of other packages.
const todosTable = "todos"
