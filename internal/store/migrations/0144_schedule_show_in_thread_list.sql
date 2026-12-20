-- +goose Up
-- Bot 线程（0142）的定时版：Bot 建的无项目、无 Space 的 new_thread 定时开出的线程缺省是 Bot 线程（只在 Bot 界面）；
-- show_in_thread_list = 1 时照普通线程进主人的线程侧栏。主人建的定时不受影响（一律显示）。
ALTER TABLE schedules ADD COLUMN show_in_thread_list INTEGER NOT NULL DEFAULT 0 CHECK (show_in_thread_list IN (0, 1));

-- +goose Down
ALTER TABLE schedules DROP COLUMN show_in_thread_list;
