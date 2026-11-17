//go:build linux

package website

import "testing"

// TestHashAPR1 用 openssl passwd -apr1 的输出核对实现：Nginx 内置的 ngx_crypt_apr1
// 使用同一算法，哈希值可以直接写入 auth_basic_user_file。
func TestHashAPR1(t *testing.T) {
	tests := []struct{ password, salt, want string }{
		{"myPassword", "12345678", "$apr1$12345678$4GdAkRFE4EJOZKwlclo3v1"},
		{"", "12345678", "$apr1$12345678$sHuPAw7VA9xjRbJz7zKV7/"},
		{"p@ss w0rd!长", "12345678", "$apr1$12345678$jCb1P782xR26RGZue9UBr/"},
		{"aaaaaaaaaaaaaaaaaaaaaaaaaaaa", "12345678", "$apr1$12345678$vG7Jg0xyNaJHx0Wz6co2A0"},
		{"myPassword", "Ab./0123", "$apr1$Ab./0123$MMmVPIFoSsu1Jbd6wBWEG/"},
		{"p@ss w0rd!长", "Ab./0123", "$apr1$Ab./0123$nXdcrLQB1TsMEnBJm1BpE."},
		{"myPassword", "zzzzzzzz", "$apr1$zzzzzzzz$K5JmHC8lxmShXSlrJVpZw/"},
		{"", "zzzzzzzz", "$apr1$zzzzzzzz$NaFx4Liz6ojjy.0wtJ3hD."},
	}
	for _, tt := range tests {
		if got := HashAPR1(tt.password, tt.salt); got != tt.want {
			t.Errorf("HashAPR1(%q, %q) = %q, want %q", tt.password, tt.salt, got, tt.want)
		}
	}
}

// TestHashAPR1SaltHandling 确认盐值中的 $ 之后内容被忽略、超长盐值截断为 8 个字符。
func TestHashAPR1SaltHandling(t *testing.T) {
	if got := HashAPR1("myPassword", "12345678$ignored"); got != "$apr1$12345678$4GdAkRFE4EJOZKwlclo3v1" {
		t.Fatalf("HashAPR1 with trailing salt = %q", got)
	}
	if got := HashAPR1("myPassword", "123456789012"); got != "$apr1$12345678$4GdAkRFE4EJOZKwlclo3v1" {
		t.Fatalf("HashAPR1 with long salt = %q", got)
	}
	// 已生成的哈希再次作为盐值输入时，前缀与结尾都被忽略。
	if got := HashAPR1("myPassword", "$apr1$12345678$4GdAkRFE4EJOZKwlclo3v1"); got != HashAPR1("myPassword", "") {
		t.Fatalf("HashAPR1 with hash as salt = %q", got)
	}
}

// TestGenerateAPR1 确认生成的哈希结构正确，并且每次使用不同盐值。
func TestGenerateAPR1(t *testing.T) {
	first, err := GenerateAPR1("secret")
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	second, err := GenerateAPR1("secret")
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if !ValidAPR1Hash(first) || !ValidAPR1Hash(second) {
		t.Fatalf("generated hash invalid: %q %q", first, second)
	}
	if first == second {
		t.Fatalf("generated hashes collide: %q", first)
	}
	if HashAPR1("secret", first[len("$apr1$"):len(first)-23]) != first {
		t.Fatalf("generated hash cannot be recomputed: %q", first)
	}
}

// TestValidAPR1Hash 覆盖哈希格式校验：算法标识、盐值长度、结果长度和字符集。
func TestValidAPR1Hash(t *testing.T) {
	valid := []string{
		"$apr1$12345678$4GdAkRFE4EJOZKwlclo3v1",
		"$apr1$a$4GdAkRFE4EJOZKwlclo3v1",
	}
	for _, hash := range valid {
		if !ValidAPR1Hash(hash) {
			t.Errorf("ValidAPR1Hash(%q) = false, want true", hash)
		}
	}
	invalid := []string{
		"",
		"plain-password",
		"$1$12345678$4GdAkRFE4EJOZKwlclo3v1",
		"$2y$10$abcdefghijklmnopqrstuv",
		"$apr1$$4GdAkRFE4EJOZKwlclo3v1",
		"$apr1$123456789$4GdAkRFE4EJOZKwlclo3v1",
		"$apr1$12345678$short",
		"$apr1$12345678$4GdAkRFE4EJOZKwlclo3v1extra",
		"$apr1$1234;678$4GdAkRFE4EJOZKwlclo3v1",
	}
	for _, hash := range invalid {
		if ValidAPR1Hash(hash) {
			t.Errorf("ValidAPR1Hash(%q) = true, want false", hash)
		}
	}
}
