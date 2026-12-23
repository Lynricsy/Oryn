/**
 * 提问的回答里会不会有密码、密钥、验证码、银行账户一类的内容，按题干与字段名判断（提问自带「这是密码」标记的由调用方直接按
 * `secret` 处理）。宁可多判：判成敏感的回答只是不写盘、不同步、刷新前询问，照样留在页面里能取回；漏判会把密码写进存储。
 */

/**
 * - `secret`：要的就是敏感内容，取回时先遮住；
 * - `memory`：只是提到（「token 存哪里」、选项里有「用密码登录」）。除了取回时不遮，与 `secret` 一样对待；
 * - `keep`：其余的照常保存。
 */
export type AskSecrecy = "secret" | "memory" | "keep";

/** 下面的词用得到的繁体字与异体字，逐字对应 */
const TRADITIONAL =
	"碼鑰驗証證憑據銀帳帐賬戶戸號開護許權詞語認備動態簡訊複復單識簽儲連陸機郵數雙兩貸憶駕執電話恆祕錢轉匯聯絡鍵麼麽為應該長幾問環變庫資會標頭條領貨還確啟現記錄換對請綁鎖兌訪禮稅醫險駛摺別";
const SIMPLIFIED =
	"码钥验证证凭据银账账账户户号开护许权词语认备动态简讯复复单识签储连陆机邮数双两贷忆驾执电话恒秘钱转汇联络键么么为应该长几问环变库资会标头条领货还确启现记录换对请绑锁兑访礼税医险驶折别";
const toSimplified = new Map(
	[...TRADITIONAL].map((c, i) => [c, [...SIMPLIFIED][i] ?? c]),
);

/** 字段名里的 `cardNumber`、`OTPCode`、`cvv2Code` 拆成词，免得前后的字母挡住判断；`2FA` 不拆。 */
const splitCamel = (label: string) =>
	label
		.replace(/([a-z])([A-Z])/g, "$1 $2")
		.replace(/([A-Z\d])([A-Z][a-z])/g, "$1 $2");

/** 统一全角、大小写、繁简与分隔符：`ＤＢ＿ＰＷＤ` → `db pwd`，`P.I.N.` → `pin`，`密　碼` → `密码`。 */
const normalize = (label: string) =>
	[...label.toLowerCase()]
		.map((c) => toSimplified.get(c) ?? c)
		.join("")
		.replace(/[\s\p{P}\p{S}]+/gu, " ")
		.trim()
		.replace(/(?<=\p{Script=Han}) (?=\p{Script=Han})/gu, "")
		.replace(/(?<![a-z])(?:[a-z] )+[a-z](?![a-z])/g, (m) =>
			m.replaceAll(" ", ""),
		);

/** 按 {@link normalize} 之后的样子写：小写、简体、词间一个空格。`<`、`>` 是英文词的边界，不与别的字母连着。 */
const SENSITIVE = new RegExp(
	[
		// 密码、密钥、令牌
		"密[码钥匙保语]|秘[密钥匙]|金钥|私钥|钥匙|口令|暗[号语码]|令牌|权杖|凭[据证]",
		"(?:助记|助忆|恢复|复原|还原|种子|备份)(?:词|短语|单词|字句)",
		"鉴权|授权(?:头|信息)|登录(?:信息|态)|会话(?: ?(?:id|key|token|cookie)|标识|凭|密)",
		"安全(?:问题|答案)|连接字?串|数据库(?:地址|连接)|环境变量",
		"pass ?(?:words?|wds?|phrases?|codes?|keys?)>|(?:pwd|psk|jwt|otp)s?>|<(?:pswd|psw|pword|pwrd|pw)>",
		"(?:<[a-z]+ |db|database|user|smtp|root|admin|mysql|redis|sudo)pass$",
		"secrets?>|credentials?>|<creds?>|token>|(?<!<(?:max|min|total|output|completion|reasoning|many|of) )tokens>",
		"cookies?>|<bearer>|<sessions?>|session ?(?:id|key|token)s?>|web ?hooks?>",
		"<(?:pins?|pats?|seed|pem|pfx|p12|hmac|dsn|ak|sk|auth|authz|authorization)>|auth ?headers?>",
		"(?:api|app|access|private|auth|ssh|rsa|dsa|ed25519|pgp|gpg|aes|signing|encryption|decryption|master|recovery|backup|secret|client|deploy|account|service|shared|session|licen[cs]e|product|activation|storage|root) ?keys?>",
		"^keys?$|(?<= )(?<!<(?:primary|foreign|partition|sort|cache|shard|index|composite|unique|object|json|translation|locale|shortcut|arrow|enter|any|query|row|column) )keys?>(?! (?:points?|results?|metrics?|takeaways?|features?|ideas?|words?|bindings?|board|frames?|names?|value))",
		"mnemonics?>|(?:seed|recovery|backup|secret) ?(?:phrases?|words?)>|security ?(?:questions?|answers?)>",
		"conn(?:ection)? ?str(?:ing)?s?>|(?:database|db|redis|mongo(?:db)?|postgres|mysql|amqp) ?ur[il]>|jdbc>",
		"key ?(?:stores?|chain)>|kubeconfig>|<id ?(?:rsa|ed25519|ecdsa)>|service account>|<env(?:ironment)? ?(?:file|vars?|variables?)>",
		// 验证码
		"(?:验证号?|校验|核验|认证|动态|恢复|复原|还原|备份|备用|安全|授权|访问|存取|解锁|一次性|短信|简讯|手机|邮箱|邮件|电话|语音|支付|付款|收款|交易|取款|提款|提现|取货|提货|激活|启用|兑换|充值|邀请|配对|绑定|登[录陆入]|确认|识别|通行|谷歌|[两二]步|二次|双重|pin ?|\\d ?位(?:数字)?|[四六八]位(?:数字)?|收到的.{0,6})码",
		"通行证|(?:[两二]步|双因[素子]|双重|多因素|多重)(?:身份)?(?:验证|认证)",
		"(?:verification|verify|security|authentication|authenticator|authorization|auth|access|log ?in|sign ?in|sms|text|email|phone|2 ?fa|mfa|totp|two factor|2 step|backup|recovery|one ?time|confirm(?:ation)?|activation|invit(?:e|ation)|pairing|device|unlock|pin|reset|redeem|redemption|gift|sort|swift|\\d ?digit) ?codes?>",
		"<(?:enter|type|input|paste)(?: [a-z]+){0,3} codes?>|<(?:2 ?fa|u2f|mfa|two factor|two step|2 step|multi factor)>|authenticator>|(?:magic|reset) ?links?>",
		// 银行、支付与证件
		"银行(?:卡|账|户|信息)|开户|户名|户口|账[户号]|卡[号密]|(?:信用|储蓄|借记|贷记|金融|提款|取款|工资|礼品|充值)卡|存折|取款|提款|提现|转账|汇款|卡.{0,8}有效期|^有效(?:期|年月)",
		"身[份分]证|证件号|护照|驾[照驶]|社保|社会保[险障]|医保|税号",
		"<(?:cvv2?|cvc2?|csc|cvn|ccv|ssn|iban|bic|bank|passport|amex|mastercard)>|<accounts?>|withdrawals?>",
		"(?:card|account|acct|passport|licen[cs]e|national id|tax id|routing|<id) ?(?:numbers?|num|no|nr)>",
		"card ?(?:holder|expir[a-z]*|exp|details|info|code|pin|data)>|(?:bank|credit|debit|visa|gift|payment|atm) ?cards?>|<cc ?(?:num(?:ber)?|exp)",
		"<exp(?:iry|iration)? ?(?:date|month|year)>|^expiry$|social ?security>|<(?:national|tax) ?id>|driver ?s? licen[cs]e>",
	]
		.join("|")
		.replaceAll(/(?<!\?)<(?![=!])/g, "(?<![a-z])")
		.replaceAll(">", "(?![a-z])"),
);
/** 在谈做法、不是要内容本身 */
const DISCUSSES =
	/怎么|怎样|如何|为什么|为何|是否|要不要|应该|哪|多久|多长|策略|方案|(?<![a-z])(?:how|why|where|which|whether|should)(?![a-z])/;

export function secrecyOf(...labels: readonly string[]): AskSecrecy {
	let found: AskSecrecy = "keep";
	for (const label of labels) {
		// 零宽字符会把词拆开
		const plain = label.normalize("NFKC").replace(/\p{Cf}/gu, "");
		const whole = normalize(plain);
		if (!SENSITIVE.test(whole) && !SENSITIVE.test(normalize(splitCamel(plain))))
			continue;
		if (!DISCUSSES.test(whole)) return "secret";
		found = "memory";
	}
	return found;
}

/** 题干看不出来、但选项里提到密码一类的词：回答可能带着，不写盘；选项只是列举，不当作就是要它。 */
export function withOptions(
	secrecy: AskSecrecy,
	options: readonly string[],
): AskSecrecy {
	return secrecy === "keep" && secrecyOf(...options) !== "keep"
		? "memory"
		: secrecy;
}
