-- 0234: 声明式应用（M2-B）独立安装轨道的命名空间护栏。
--
-- `local.<slug>` 是自建（未签名）声明式应用的保留命名空间：
--   * id 以 `local.` 开头 ⇔ publisher = 'local'（双向约束，官方 / 第三方签名包无法占用，
--     声明式应用也无法冒充官方或第三方 ID）；
--   * `local` 不是可信发布者，plugin_trusted_publishers 不允许出现该名称，
--     否则有人可以为 `local` 登记公钥，把签名包装成自建应用或反过来。
-- 这些约束在应用层之外再设一道数据库层兜底，保证即使绕过服务层写库也无法破坏命名空间。

ALTER TABLE integration.plugins
    ADD CONSTRAINT plugins_local_namespace_chk
    CHECK ((id LIKE 'local.%') = (publisher = 'local'));

ALTER TABLE integration.plugin_packages
    ADD CONSTRAINT plugin_packages_local_namespace_chk
    CHECK ((plugin_id LIKE 'local.%') = (publisher = 'local'));

ALTER TABLE integration.plugin_packages
    ADD CONSTRAINT plugin_packages_local_unsigned_chk
    CHECK (publisher <> 'local' OR signature = '');

ALTER TABLE integration.plugin_trusted_publishers
    ADD CONSTRAINT plugin_trusted_publishers_not_local_chk
    CHECK (publisher <> 'local');
