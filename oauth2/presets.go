package oauth2

// GitHub 返回 GitHub OAuth App 的常用配置。
// GitHub 的邮箱可能为空（用户未公开），必要时调用 /user/emails 补充。
func GitHub(clientID, clientSecret, redirectURL string) Config {
	return Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		AuthURL:      "https://github.com/login/oauth/authorize",
		TokenURL:     "https://github.com/login/oauth/access_token",
		UserInfoURL:  "https://api.github.com/user",
		RedirectURL:  redirectURL,
		Scopes:       []string{"read:user", "user:email"},
		AuthStyle:    AuthStylePost,
		UserAgent:    "RapidGo-OAuth2",
	}
}

// Google 返回 Google OIDC 的常用配置。
func Google(clientID, clientSecret, redirectURL string) Config {
	return Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		AuthURL:      "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL:     "https://oauth2.googleapis.com/token",
		UserInfoURL:  "https://openidconnect.googleapis.com/v1/userinfo",
		RedirectURL:  redirectURL,
		Scopes:       []string{"openid", "email", "profile"},
		AuthStyle:    AuthStylePost,
		UserAgent:    "RapidGo-OAuth2",
	}
}
