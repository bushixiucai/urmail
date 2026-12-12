/**
 * urMail 视图 DSL v1 —— 类型、文档校验器与受限表达式求值器。
 *
 * 平台中立的 JSON 视图描述，不含 HTML / JS / 任意表达式。核心渲染器（Web / PWA）与服务端校验器
 * （Go：internal/domain/dsl）对同一批夹具（fixtures/）给出一致的结果。
 */

export * from "./types";
export {
    validateDocument,
    isDegradable,
    IssueCodes,
    Limits,
    type CollectionInfo,
    type FieldInfo,
    type Issue,
    type ProviderInfo,
    type ValidateOptions,
} from "./validate";
export {
    evalExpr,
    validateExpr,
    exprRefs,
    exprErrorCode,
    formatNumber,
    isForbiddenKey,
    ExprError,
    ExprErrorCodes,
    EXPR_ROOTS,
    type EvalOptions,
    type ExprErrorCode,
    type ExprRef,
    type ExprRoot,
    type ExprValue,
} from "./expr";
