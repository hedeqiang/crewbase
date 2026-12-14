import "../styles/29a-ds-results.css";
import type { DataSourceDriver } from "../api";
import mysqlIcon from "../assets/datasources/mysql.svg";
import mysqlDarkIcon from "../assets/datasources/mysql-dark.svg";
import postgresIcon from "../assets/datasources/postgres.svg";
import elasticsearchIcon from "../assets/datasources/elasticsearch.svg";
import elasticsearchDarkIcon from "../assets/datasources/elasticsearch-dark.svg";
import clickhouseIcon from "../assets/datasources/clickhouse.svg";
import sqliteIcon from "../assets/datasources/sqlite.svg";
import alibabacloudIcon from "@lobehub/icons-static-svg/icons/alibabacloud-color.svg";

const DRIVER_ICON: Record<DataSourceDriver, { light: string; dark?: string }> = {
  mysql: { light: mysqlIcon, dark: mysqlDarkIcon },
  postgres: { light: postgresIcon },
  elasticsearch: { light: elasticsearchIcon, dark: elasticsearchDarkIcon },
  clickhouse: { light: clickhouseIcon },
  sqlite: { light: sqliteIcon },
  aliyun_sls: { light: alibabacloudIcon },
};

export function DriverBadge({ driver, size = "md" }: { driver: DataSourceDriver; size?: "sm" | "md" | "lg" }) {
  const ic = DRIVER_ICON[driver];
  return (
    <span className={`ds-badge d-${driver}` + (size === "sm" ? " sm" : size === "lg" ? " lg" : "")} aria-hidden="true">
      {ic?.dark ? (
        <>
          <img className="ds-ic-light" src={ic.light} alt="" draggable={false} />
          <img className="ds-ic-dark" src={ic.dark} alt="" draggable={false} />
        </>
      ) : ic ? (
        <img src={ic.light} alt="" draggable={false} />
      ) : null}
    </span>
  );
}
