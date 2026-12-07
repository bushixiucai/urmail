-- Revert W4 Workspace Core Apps: Tasks & Notes Schema
DROP TABLE IF EXISTS workspace.note_attachments;
DROP TABLE IF EXISTS workspace.note_comments;
DROP TABLE IF EXISTS workspace.note_revisions;
DROP TABLE IF EXISTS workspace.notes;
DROP TABLE IF EXISTS workspace.note_spaces;
DROP TABLE IF EXISTS workspace.tasks;
DROP SCHEMA IF EXISTS workspace;
